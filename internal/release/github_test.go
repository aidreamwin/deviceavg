package release

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSignedReleaseAndChecksum(t *testing.T) {
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const repo = "example/deviceavg"
	const version = "v1.10.0"
	const name = "deviceavg-hub-linux-amd64"
	const binary = "release fixture"
	data := fmt.Sprintf("repository %s\ntag %s\n%x  %s\n", repo, version, sha256.Sum256([]byte(binary)), name)
	signature := ed25519.Sign(private, []byte(data))
	source, err := GitHub(repo, pub)
	if err != nil {
		t.Fatal(err)
	}
	assets := map[string]string{
		"/" + repo + "/releases/latest/download/manifest.txt":          data,
		"/" + repo + "/releases/download/" + version + "/manifest.sig": string(signature),
		"/" + repo + "/releases/download/" + version + "/" + name:      binary,
	}
	source.client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		data, found := assets[request.URL.Path]
		status := 200
		if !found {
			status = 404
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	ctx := context.Background()
	manifest, err := source.Load(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Tag != version || !Newer(manifest.Tag, "v1.9.9") || Newer("v1.9.9", manifest.Tag) {
		t.Fatalf("wrong version comparison: %+v", manifest)
	}
	var output strings.Builder
	if err := source.Download(ctx, manifest, name, &output); err != nil || output.String() != binary {
		t.Fatalf("expected signed binary: %v", err)
	}
	assets["/"+repo+"/releases/download/"+version+"/"+name] = "tampered binary"
	if err := source.Download(ctx, manifest, name, io.Discard); err == nil {
		t.Fatal("accepted a binary with a mismatched checksum")
	}
	assets["/"+repo+"/releases/latest/download/manifest.txt"] = strings.Replace(data, name, "other", 1)
	if _, err := source.Load(ctx, ""); err == nil {
		t.Fatal("accepted modified manifest")
	}
}
