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

func ValidRepo(repo string) bool {
	left, right, _ := strings.Cut(repo, "/")
	return repoPattern.MatchString(repo) && left != "." && left != ".." && right != "." && right != ".."
}

func ValidTag(tag string) bool { return tagPattern.MatchString(tag) }

func Newer(candidate, current string) bool {
	if !ValidTag(candidate) || !ValidTag(current) {
		return false
	}
	a, b := strings.Split(candidate[1:], "."), strings.Split(current[1:], ".")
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
	Tag    string
	Assets map[string]string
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
	if !ok || !ValidTag(tag) {
		return Manifest{}, errors.New("release manifest has an invalid tag")
	}
	manifest := Manifest{Tag: tag, Assets: make(map[string]string)}
	for _, line := range lines[2:] {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || !model.ValidHash(digest) || !model.ValidName(name) || manifest.Assets[name] != "" {
			return Manifest{}, fmt.Errorf("invalid release asset entry for %q", name)
		}
		manifest.Assets[name] = digest
	}
	return manifest, nil
}
