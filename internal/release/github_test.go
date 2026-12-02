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

func TestUnsignedReleaseChannels(t *testing.T) {
	const repo = "example/deviceavg"
	const mainBase = "/" + repo + "/releases/download/latest/"
	const stableBase = "/" + repo + "/releases/latest/download/"
	const current = "main-10.1-0123456789ab"
	const previous = "main-9.2-123456789abc"
	const stable = "v1.0.0"
	const binaryName = "deviceavg-updater-windows-arm64"
	const binary = "main build fixture"
	mainManifest := func(version string) string {
		return fmt.Sprintf("repository %s\ntag latest\nversion %s\n%x  %s-%s.exe\n",
			repo, version, sha256.Sum256([]byte(binary)), binaryName, version)
	}
	assets := map[string]string{
		mainBase + "manifest.txt":                       mainManifest(current),
		mainBase + "manifest-" + previous + ".txt":      mainManifest(previous),
		mainBase + binaryName + "-" + previous + ".exe": binary,
		stableBase + "manifest.txt": fmt.Sprintf("repository %s\ntag %s\n%x  %s.exe\n",
			repo, stable, sha256.Sum256([]byte(binary)), binaryName),
	}
	source, err := GitHub(repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	source.client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		response := &http.Response{StatusCode: 404}
		data, ok := assets[request.URL.Path]
		if ok {
			response.StatusCode = 200
		}
		response.Body = io.NopCloser(strings.NewReader(data))
		return response, nil
	})
	ctx := context.Background()
	main, err := source.Load(ctx, MainTag)
	if err != nil || main.Version != current || !main.HasBinary(binaryName+".exe") {
		t.Fatalf("main release = %+v, %v", main, err)
	}
	tagged, err := source.Load(ctx, "")
	if err != nil || tagged.Version != stable {
		t.Fatalf("stable release = %+v, %v", tagged, err)
	}
	if !Newer(current, previous) || !Newer("main-10.2-0123456789ab", current) ||
		Newer(previous, current) || Newer(current, current) || Newer(stable, current) || Newer(current, stable) {
		t.Fatal("incorrect update ordering across builds and release channels")
	}
	pinned, err := source.Load(ctx, previous)
	if err != nil || pinned.Version != previous {
		t.Fatalf("pinned main release = %+v, %v", pinned, err)
	}
	var output strings.Builder
	if err := source.Download(ctx, pinned, binaryName+".exe", &output); err != nil || output.String() != binary {
		t.Fatalf("pinned binary download = %q, %v", output.String(), err)
	}
	assets[mainBase+"manifest-"+previous+".txt"] = mainManifest(current)
	if _, err := source.Load(ctx, previous); err == nil {
		t.Fatal("accepted a different build for a pinned main version")
	}
	source.key = make(ed25519.PublicKey, ed25519.PublicKeySize)
	if _, err := source.Load(ctx, MainTag); err == nil {
		t.Fatal("accepted an unsigned release with a pinned key")
	}
}
