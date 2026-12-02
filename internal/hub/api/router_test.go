package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/store"
)

func TestRouterContract(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	admin := local.Random(32)
	handler, err := NewRouter(config.Hub{AdminToken: admin, SecureCookie: true}, db, nil, fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("DeviceAVG console")},
		"app.js":     &fstest.MapFile{Data: []byte("fixture")},
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(req *http.Request, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s returned %d, expected %d", req.Method, req.URL.Path, w.Code, status)
		}
		return w
	}
	request := func(method, path, token string, body any) *http.Request {
		t.Helper()
		var data []byte
		if body != nil {
			var err error
			data, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(data))
		r.RemoteAddr = "192.168.1.25:40000"
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		return r
	}

	page := call(request(http.MethodGet, "/", "", nil), http.StatusOK)
	if page.Body.String() != "DeviceAVG console" || page.Header().Get("Cache-Control") != "no-cache" ||
		page.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("console assets lost content or response headers")
	}
	call(request(http.MethodHead, "/app.js", "", nil), http.StatusOK)
	publicHTTP := request(http.MethodGet, "/healthz", "", nil)
	publicHTTP.RemoteAddr = "203.0.113.1:40000"
	publicHTTP.Header.Set("X-Forwarded-For", "192.168.1.25")
	call(publicHTTP, http.StatusForbidden)
	publicHTTPS := request(http.MethodGet, "https://hub.example.test/healthz", "", nil)
	publicHTTPS.RemoteAddr = publicHTTP.RemoteAddr
	call(publicHTTPS, http.StatusOK)
	method := call(request(http.MethodPost, "/healthz", "", nil), http.StatusMethodNotAllowed)
	if allow := method.Header().Get("Allow"); !strings.Contains(allow, "GET") || !strings.Contains(allow, "HEAD") {
		t.Fatalf("unexpected Allow header %q", allow)
	}
	call(request(http.MethodGet, "/api/v1/runners/", admin, nil), http.StatusNotFound)
	call(request(http.MethodGet, "/api/v1/session", "", nil), http.StatusUnauthorized)

	call(request(http.MethodPost, "/api/v1/login", "", map[string]string{"token": admin}), http.StatusForbidden)
	login := request(http.MethodPost, "/api/v1/login", "", map[string]string{"token": admin})
	login.Header.Set("X-DeviceAVG-Request", "1")
	cookies := call(login, http.StatusOK).Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookie || !cookies[0].HttpOnly ||
		!cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("session cookie lost its security attributes")
	}
	session := request(http.MethodHead, "/api/v1/session", "", nil)
	session.AddCookie(cookies[0])
	call(session, http.StatusOK)
	ticketRequest := request(http.MethodPost, "/api/v1/enrollments", "", nil)
	ticketRequest.AddCookie(cookies[0])
	call(ticketRequest, http.StatusForbidden)
	ticketRequest.Header.Set("X-DeviceAVG-Request", "1")
	ticketResponse := call(ticketRequest, http.StatusCreated)
	var ticket store.Ticket
	if err := json.Unmarshal(ticketResponse.Body.Bytes(), &ticket); err != nil {
		t.Fatal(err)
	}

	runnerID, secret := local.Random(12), local.Random(32)
	enroll := model.Enroll{ID: runnerID, Secret: secret, Ticket: ticket.Token}
	call(request(http.MethodPost, "/api/v1/runner/enroll", "", enroll), http.StatusOK)
	sample := model.Sample{At: time.Now().UnixMilli()}
	action := model.Action{ID: "test", Label: "Test", Revision: local.Random(32)}
	sync := model.Sync{Name: "fixture", Machine: local.Random(32), Sample: &sample, Actions: []model.Action{action}}
	call(request(http.MethodPost, "/api/v1/runner/sync", secret, sync), http.StatusOK)
	call(request(http.MethodGet, "/api/v1/runners", secret, nil), http.StatusUnauthorized)
	history := call(request(http.MethodGet, "/api/v1/runners/"+runnerID+"/metrics?limit=1", admin, nil), http.StatusOK)
	var samples []model.Sample
	if err := json.Unmarshal(history.Body.Bytes(), &samples); err != nil || len(samples) != 1 || samples[0].At != sample.At {
		t.Fatal("metrics route failed to load the enrolled runner's sample")
	}

	created := call(request(http.MethodPost, "/api/v1/jobs", admin, map[string]string{
		"runner_id": runnerID, "action": action.ID,
	}), http.StatusCreated)
	var job model.Job
	if err := json.Unmarshal(created.Body.Bytes(), &job); err != nil || !model.ValidID(job.ID) {
		t.Fatal("job route failed to create a job")
	}
	call(request(http.MethodGet, "/api/v1/jobs/"+job.ID, admin, nil), http.StatusOK)
	call(request(http.MethodGet, "/api/v1/updates/hub", admin, nil), http.StatusOK)
}
