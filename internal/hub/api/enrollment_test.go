package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/store"
)

func TestRunnerInstallUsesOneEnrollmentTicket(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	admin := local.Random(32)
	handler, err := NewRouter(config.Hub{AdminToken: admin}, db, nil, fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	call := func(token, hubURL string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(map[string]string{"hub_url": hubURL})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/enrollments/install", strings.NewReader(string(data)))
		req.RemoteAddr = "192.168.1.25:40000"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	const origin = "http://192.168.1.20:8080"
	if w := call("", origin); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request returned %d", w.Code)
	}
	if w := call(admin, "http://hub.example.org"); w.Code != http.StatusBadRequest {
		t.Fatalf("insecure remote address returned %d", w.Code)
	}
	if w := call(admin, "https://[2001:db8::1]:8443"); w.Code != http.StatusCreated {
		t.Fatalf("HTTPS address returned %d", w.Code)
	}
	w := call(admin, origin+"/")
	if w.Code != http.StatusCreated || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected response: %d %v", w.Code, w.Header())
	}
	var response struct {
		store.Ticket
		Commands map[string]string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !model.ValidHash(response.Token) || response.Expires == 0 || len(response.Commands) != 2 {
		t.Fatal("expected both commands and a time-limited token")
	}
	for platform, expected := range map[string][]string{
		"linux":   {"install.sh", "| sudo bash -s -- runner --hub-url '" + origin + "'", "--enrollment-token '" + response.Token + "'"},
		"windows": {"install.ps1", "-Role runner -HubUrl '" + origin + "'", "-EnrollmentTokenFile"},
	} {
		command := response.Commands[platform]
		expected = append(expected, response.Token)
		for _, value := range expected {
			if !strings.Contains(command, value) {
				t.Fatalf("%s command is missing an expected argument", platform)
			}
		}
		if strings.ContainsAny(command, "\r\n") || strings.Contains(command, admin) {
			t.Fatalf("%s command includes a newline or the administrator credential", platform)
		}
	}
	if !strings.HasPrefix(response.Commands["linux"], "curl -fsSL ") {
		t.Fatal("Linux installation command must start with curl")
	}
	if err := db.Enroll(t.Context(), model.Enroll{
		ID: local.Random(12), Secret: local.Random(32), Ticket: response.Token,
	}); err != nil {
		t.Fatalf("installation ticket was unusable: %v", err)
	}
}
