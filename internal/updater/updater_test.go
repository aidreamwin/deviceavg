package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/release"
)

type testAssets map[string]string

func (a testAssets) RoundTrip(r *http.Request) (*http.Response, error) {
	data, ok := a[r.URL.Path]
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data))}, nil
}

func TestApplyUpdateRestartsAndRestoresPriorBinary(t *testing.T) {
	dir := t.TempDir()
	const (
		repo = "example/deviceavg"
		name = "deviceavg-runner-linux-amd64"
	)
	prior := http.DefaultTransport
	assets := testAssets{}
	http.DefaultTransport = assets
	t.Cleanup(func() { http.DefaultTransport = prior })
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	source, err := release.GitHub(repo, pub)
	if err != nil {
		t.Fatal(err)
	}
	signed := func(version, binary string) {
		body := fmt.Sprintf("repository %s\ntag %s\n%x  %s\n", repo, version, sha256.Sum256([]byte(binary)), name)
		path := "/" + repo + "/releases/download/" + version + "/"
		assets[path+"manifest.txt"] = body
		assets[path+"manifest.sig"] = string(ed25519.Sign(priv, []byte(body)))
		assets[path+name] = binary
	}
	binary := filepath.Join(dir, "deviceavg-runner")
	m := &manager{
		config: Config{Binary: binary, Role: "runner", InitialVersion: "v1.0.0"}, source: source,
		asset: name, backup: binary + ".previous", stateFile: filepath.Join(dir, "update.json"),
		requests: make(chan model.ApplyUpdate, 1),
	}
	if err := os.WriteFile(binary, []byte("release 1.0.0"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := m.open(); err != nil {
		t.Fatal(err)
	}
	readBinary := func() string {
		t.Helper()
		data, err := os.ReadFile(binary)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	request := func(req model.ApplyUpdate, expected int) {
		t.Helper()
		data, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		writer := httptest.NewRecorder()
		message := httptest.NewRequest("POST", "/apply", strings.NewReader(string(data)))
		message.Header.Set("Content-Type", "application/json")
		m.applyHTTP(writer, message)
		if writer.Code != expected {
			t.Fatalf("update request status %d, want %d: %s", writer.Code, expected, writer.Body)
		}
	}

	const first = "v1.1.0"
	signed(first, "release 1.1.0")
	m.latest = first
	m.restart = func(context.Context) error {
		if readBinary() != "release 1.1.0" {
			t.Fatal("service restarted before the verified binary was installed")
		}
		return nil
	}
	update := model.ApplyUpdate{ID: local.Random(12), Version: first}
	request(update, http.StatusAccepted)
	request(update, http.StatusOK)
	m.apply(context.Background(), <-m.requests)
	if m.state.Current != first || m.state.Status != "succeeded" {
		t.Fatalf("successful installation state %+v", m.state)
	}
	if _, err := os.Stat(m.backup); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected previous binary after successful restart: %v", err)
	}
	request(model.ApplyUpdate{ID: local.Random(12), Version: "v1.0.0"}, http.StatusConflict)

	const second = "v1.2.0"
	signed(second, "release 1.2.0")
	m.latest = second
	var restarted []string
	m.restart = func(context.Context) error {
		installed := readBinary()
		restarted = append(restarted, installed)
		if installed == "release 1.2.0" {
			return errors.New("simulated service startup failure")
		}
		return nil
	}
	request(model.ApplyUpdate{ID: local.Random(12), Version: second}, http.StatusAccepted)
	m.apply(context.Background(), <-m.requests)
	if len(restarted) != 2 || restarted[0] != "release 1.2.0" || restarted[1] != "release 1.1.0" {
		t.Fatalf("restart sequence after rollback %q", restarted)
	}
	var disk model.Update
	if err := local.ReadJSON(m.stateFile, &disk); err != nil {
		t.Fatal(err)
	}
	if disk.Current != first || disk.Status != "failed" || !strings.Contains(disk.Message, "simulated service startup failure") {
		t.Fatalf("rollback state on disk %+v", disk)
	}
}
