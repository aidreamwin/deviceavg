package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/runner"
	"deviceavg/internal/store"
	"deviceavg/internal/transport"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type toolTestTransport struct{ token string }

func (rt toolTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+rt.token)
	return http.DefaultTransport.RoundTrip(req)
}

func TestRunnerToolsHTTPAndMCP(t *testing.T) {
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
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	ticket, err := db.NewTicket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Runner{HubURL: server.URL, EnrollmentToken: ticket.Token,
		DataDir: t.TempDir(), Name: "tools-fixture", SampleSeconds: 2}
	done := make(chan error, 1)
	go func() { done <- runner.Serve(ctx, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var runnerID string
	for runnerID == "" {
		rows, err := db.Runners(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 && rows[0].Online && len(rows[0].Tools) >= 3 {
			runnerID = rows[0].ID
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("Runner did not advertise its tools")
		case <-time.After(100 * time.Millisecond):
		}
	}

	call := func(method, path, token string, input, output any, headers ...http.Header) error {
		return transport.Do(ctx, server.Client(), method, server.URL+path, token, input, output, headers...)
	}
	checkStatus := func(err error, want int) {
		t.Helper()
		var response *transport.Error
		if !errors.As(err, &response) || response.Status != want {
			t.Fatalf("expected HTTP %d, got %v", want, err)
		}
	}
	toolPath := "/api/v1/runners/" + runnerID + "/tools/"
	text := "DeviceAVG tool payload"
	write := model.ToolInput{Path: "nested/notes.txt", Content: &text}
	checkStatus(call(http.MethodPost, toolPath+model.ToolWriteFile, "", write, nil), http.StatusUnauthorized)
	checkStatus(call(http.MethodPost, toolPath+model.ToolReadFile, admin, model.ToolInput{Path: "../runner.json"}, nil), http.StatusBadRequest)
	checkStatus(call(http.MethodGet, "/mcp", "", nil, nil), http.StatusUnauthorized)
	checkStatus(call(http.MethodGet, "/mcp", admin, nil, nil, http.Header{"Origin": {"https://unrelated.example"}}), http.StatusForbidden)
	var job model.Job
	if err := call(http.MethodPost, toolPath+model.ToolWriteFile, admin, write, &job); err != nil {
		t.Fatal(err)
	}
	if job.Status != model.Queued || job.ToolInput != nil {
		t.Fatalf("unexpected submission result: %+v", job)
	}
	for job.Status == model.Queued || job.Status == model.Running {
		jobID := job.ID
		job = model.Job{}
		if err := call(http.MethodGet, "/api/v1/jobs/"+jobID, admin, nil, &job); err != nil {
			t.Fatal(err)
		}
		if job.ToolInput != nil {
			t.Fatal("job status response included tool input")
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	if job.Status != model.Succeeded || job.Result == nil || !job.Result.Success {
		t.Fatalf("file write failed: %+v result=%+v", job, job.Result)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "deviceavg-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: toolTestTransport{token: admin}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	read := func(path string, wantError bool) model.Job {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: model.ToolReadFile,
			Arguments: readFileArgs{RunnerID: runnerID, Path: path}})
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError != wantError || len(result.Content) == 0 {
			t.Fatalf("unexpected MCP result: %+v", result)
		}
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var job model.Job
		if err := json.Unmarshal(data, &job); err != nil {
			t.Fatal(err)
		}
		return job
	}
	job = read(write.Path, false)
	if job.Status != model.Succeeded || job.Result == nil || job.Result.Output != text {
		t.Fatalf("MCP returned the wrong file contents: %+v result=%+v", job, job.Result)
	}
	job = read("missing.txt", true)
	if job.Status != model.Failed || job.Result == nil || job.Result.Error == "" {
		t.Fatalf("MCP lost the Runner error: %+v result=%+v", job, job.Result)
	}
}
