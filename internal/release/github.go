package release

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

type Source struct {
	repo   string
	key    ed25519.PublicKey
	client *http.Client
}

func GitHub(repo string, publicKey ed25519.PublicKey) (*Source, error) {
	if !ValidRepo(repo) || (len(publicKey) != 0 && len(publicKey) != ed25519.PublicKeySize) {
		return nil, errors.New("invalid release repository or public key")
	}
	return &Source{repo: repo, key: publicKey, client: &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Scheme != "https" {
				return errors.New("invalid GitHub release redirect")
			}
			switch req.URL.Host {
			case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
				return nil
			default:
				return errors.New("unexpected GitHub release host")
			}
		},
	}}, nil
}

// Load takes an exact version, MainTag for the current main build, or an empty
// string for the latest stable release. Exact main builds share the rolling tag.
func (s *Source) Load(ctx context.Context, version string) (Manifest, error) {
	tag, index := version, "manifest.txt"
	mainBuild := IsMainVersion(version)
	switch {
	case mainBuild:
		tag, index = MainTag, "manifest-"+version+".txt"
	case version == "", version == MainTag, ValidTag(version):
	default:
		return Manifest{}, errors.New("invalid version")
	}
	manifestBytes, err := s.fetchSmall(ctx, tag, index, 64*1024)
	if err != nil {
		return Manifest{}, err
	}
	m, err := parseManifest(manifestBytes, s.repo)
	if err != nil {
		return Manifest{}, err
	}
	if (tag == "" && !ValidTag(m.Tag)) || (tag != "" && m.Tag != tag) || (mainBuild && m.Version != version) {
		return Manifest{}, errors.New("release manifest version does not match request")
	}
	if len(s.key) != 0 {
		name := "manifest.sig"
		if m.Tag == MainTag {
			name = "manifest-" + m.Version + ".sig"
		}
		signature, err := s.fetchSmall(ctx, m.Tag, name, ed25519.SignatureSize)
		if err != nil {
			return Manifest{}, err
		}
		if !ed25519.Verify(s.key, manifestBytes, signature) {
			return Manifest{}, errors.New("release manifest signature verification failed")
		}
	}
	return m, nil
}

func (s *Source) Download(ctx context.Context, manifest Manifest, name string, dst io.Writer) error {
	name = manifest.binaryAsset(name)
	digest := manifest.Assets[name]
	if (manifest.Tag != MainTag && !ValidTag(manifest.Tag)) || digest == "" {
		return fmt.Errorf("release does not contain %s", name)
	}
	body, err := s.get(ctx, manifest.Tag, name)
	if err != nil {
		return err
	}
	defer body.Close()
	hash := sha256.New()
	const size = 128 * 1024 * 1024
	n, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(body, size+1))
	if err != nil {
		return err
	}
	if n < 1 || n > size || hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("downloaded binary failed checksum verification")
	}
	return nil
}

func (s *Source) fetchSmall(ctx context.Context, tag, name string, limit int64) ([]byte, error) {
	body, err := s.get(ctx, tag, name)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, fmt.Errorf("invalid size for release asset %s", name)
	}
	return data, nil
}

func (s *Source) get(ctx context.Context, tag, name string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, DownloadBase(s.repo, tag)+name, nil)
	if err != nil {
		return nil, err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		return nil, fmt.Errorf("fetch release asset %s: %s", name, res.Status)
	}
	return res.Body, nil
}

// DownloadBase uses GitHub's latest stable release when tag is empty.
func DownloadBase(repo, tag string) string {
	release := "latest/download/"
	if tag != "" {
		release = "download/" + tag + "/"
	}
	return "https://github.com/" + repo + "/releases/" + release
}
