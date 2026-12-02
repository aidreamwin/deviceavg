package release

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"deviceavg/internal/model"
)

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
var tagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
var mainVersionPattern = regexp.MustCompile(`^main-([1-9][0-9]{0,8})\.([1-9][0-9]{0,5})-[0-9a-f]{12}$`)
var assetPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

const MainTag = "latest"

func ValidRepo(repo string) bool {
	left, right, _ := strings.Cut(repo, "/")
	return repoPattern.MatchString(repo) && left != "." && left != ".." && right != "." && right != ".."
}

func ValidTag(tag string) bool { return tagPattern.MatchString(tag) }

func IsMainVersion(version string) bool { return mainVersionPattern.MatchString(version) }

func ValidVersion(version string) bool { return ValidTag(version) || IsMainVersion(version) }

func Newer(candidate, current string) bool {
	if ValidTag(candidate) && ValidTag(current) {
		return newerNumbers(strings.Split(candidate[1:], "."), strings.Split(current[1:], "."))
	}
	a, b := mainVersionPattern.FindStringSubmatch(candidate), mainVersionPattern.FindStringSubmatch(current)
	return a != nil && b != nil && newerNumbers(a[1:], b[1:])
}

func newerNumbers(a, b []string) bool {
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

func PublicKey(data []byte) (ed25519.PublicKey, error) {
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" || len(strings.TrimSpace(string(rest))) > 0 {
		return nil, errors.New("expected one PEM-encoded Ed25519 public key")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	public, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("expected Ed25519 public key")
	}
	return public, nil
}

type Manifest struct {
	Tag     string
	Version string
	Assets  map[string]string
}

func (m Manifest) HasBinary(name string) bool { return m.Assets[m.binaryAsset(name)] != "" }

func (m Manifest) binaryAsset(name string) string {
	if m.Tag == MainTag {
		base := strings.TrimSuffix(name, ".exe")
		return base + "-" + m.Version + name[len(base):]
	}
	return name
}

func parseManifest(data []byte, repo string) (Manifest, error) {
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) < 3 {
		return Manifest{}, errors.New("release manifest is incomplete")
	}
	repository, ok := strings.CutPrefix(lines[0], "repository ")
	if !ok || !strings.EqualFold(repository, repo) {
		return Manifest{}, errors.New("release manifest belongs to another repository")
	}
	tag, ok := strings.CutPrefix(lines[1], "tag ")
	if !ok || (tag != MainTag && !ValidTag(tag)) {
		return Manifest{}, errors.New("release manifest has an invalid tag")
	}
	version, entries := tag, lines[2:]
	if tag == MainTag {
		version, ok = strings.CutPrefix(entries[0], "version ")
		if !ok || !IsMainVersion(version) || len(entries) < 2 {
			return Manifest{}, errors.New("release manifest has an invalid main build version")
		}
		entries = entries[1:]
	}
	manifest := Manifest{Tag: tag, Version: version, Assets: make(map[string]string)}
	for _, line := range entries {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || !model.ValidHash(digest) || !assetPattern.MatchString(name) || manifest.Assets[name] != "" {
			return Manifest{}, fmt.Errorf("invalid release asset entry for %q", name)
		}
		manifest.Assets[name] = digest
	}
	return manifest, nil
}
