package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"deviceavg/internal/model"
	"deviceavg/internal/transport"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpRunner struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Online bool     `json:"online"`
	Tools  []string `json:"tools,omitempty"`
}

type mcpRunners struct {
	Runners []mcpRunner `json:"runners"`
}

type shellArgs struct {
	RunnerID string `json:"runner_id" jsonschema:"Runner identifier from list_runners"`
	Script   string `json:"script" jsonschema:"Script of up to 4096 UTF-8 bytes"`
}

type listFilesArgs struct {
	RunnerID string `json:"runner_id" jsonschema:"Runner identifier from list_runners"`
	Path     string `json:"path,omitempty" jsonschema:"Workspace-relative directory, defaulting to the workspace root"`
}

type readFileArgs struct {
	RunnerID string `json:"runner_id" jsonschema:"Runner identifier from list_runners"`
	Path     string `json:"path" jsonschema:"Workspace-relative file path"`
}

type writeFileArgs struct {
	RunnerID string `json:"runner_id" jsonschema:"Runner identifier from list_runners"`
	Path     string `json:"path" jsonschema:"Workspace-relative file path"`
	Content  string `json:"content" jsonschema:"UTF-8 text of up to 32 KiB"`
}

func (h handlers) mcpHandler(auth adminAuth) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "deviceavg", Version: model.Version}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name: "list_runners", Description: "List managed Runner identifiers, online status and available tools.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, mcpRunners, error) {
		rows, err := h.store.Runners(ctx)
		out := mcpRunners{Runners: make([]mcpRunner, 0, len(rows))}
		for _, runner := range rows {
			out.Runners = append(out.Runners, mcpRunner{ID: runner.ID, Name: runner.Name, Online: runner.Online, Tools: runner.Tools})
		}
		return nil, out, err
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_job", Description: "Get the status and output of a submitted DeviceAVG job.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input struct {
		ID string `json:"job_id" jsonschema:"Job identifier returned by a Runner tool"`
	}) (*mcp.CallToolResult, *model.Job, error) {
		if !model.ValidID(input.ID) {
			return nil, nil, errors.New("invalid job id")
		}
		job, err := h.store.Job(ctx, input.ID)
		return nil, job, err
	})
	shellPayload := func(input shellArgs) (string, model.ToolInput) {
		return input.RunnerID, model.ToolInput{Script: input.Script}
	}
	addRunnerTool(server, h, model.ToolBash, "Run a Bash script on the selected Linux Runner with its workspace as the working directory. Use get_job if it is still queued or running.", false, shellPayload)
	addRunnerTool(server, h, model.ToolPowerShell, "Run a PowerShell script on the selected Windows Runner with its workspace as the working directory. Use get_job if it is still queued or running.", false, shellPayload)
	addRunnerTool(server, h, model.ToolListFiles, "List a directory in the selected Runner workspace. Use get_job if the job is still queued or running.", true,
		func(input listFilesArgs) (string, model.ToolInput) {
			return input.RunnerID, model.ToolInput{Path: input.Path}
		})
	addRunnerTool(server, h, model.ToolReadFile, "Read a text file in the selected Runner workspace. Use get_job if the job is still queued or running.", true,
		func(input readFileArgs) (string, model.ToolInput) {
			return input.RunnerID, model.ToolInput{Path: input.Path}
		})
	addRunnerTool(server, h, model.ToolWriteFile, "Write or replace a text file in the selected Runner workspace. Use get_job if the job is still queued or running.", false,
		func(input writeFileArgs) (string, model.ToolInput) {
			return input.RunnerID, model.ToolInput{Path: input.Path, Content: &input.Content}
		})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: model.ToolBodyLimit,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !auth.validAdmin(transport.BearerToken(r)) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			transport.Fail(w, http.StatusUnauthorized, "administrator bearer token required")
			return
		}
		if !validMCPOrigin(r, auth.secureCookie) {
			transport.Fail(w, http.StatusForbidden, "invalid Origin")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		handler.ServeHTTP(w, r)
	})
}

func validMCPOrigin(r *http.Request, secureCookie bool) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	scheme := "http"
	if r.TLS != nil || secureCookie {
		scheme = "https"
	}
	origin, err := url.Parse(origins[0])
	return err == nil && origin.Scheme == scheme && strings.EqualFold(origin.Host, r.Host) &&
		origin.User == nil && origin.Path == "" && !origin.ForceQuery && origin.RawQuery == "" && origin.Fragment == ""
}

func addRunnerTool[In any](server *mcp.Server, h handlers, name, description string, readOnly bool, payload func(In) (string, model.ToolInput)) {
	mcp.AddTool(server, &mcp.Tool{
		Name: name, Description: description,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input In) (*mcp.CallToolResult, *model.Job, error) {
		runnerID, args := payload(input)
		job, err := h.store.AddToolJob(ctx, runnerID, name, args)
		if err != nil {
			return nil, nil, err
		}
		job = h.waitForToolJob(ctx, job)
		if job.Status == model.Failed {
			// The SDK skips automatic output encoding for tool errors.
			data, err := json.Marshal(job)
			if err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{IsError: true, StructuredContent: job,
				Content: []mcp.Content{&mcp.TextContent{Text: string(data)}},
			}, job, nil
		}
		return nil, job, nil
	})
}

func (h handlers) waitForToolJob(ctx context.Context, job *model.Job) *model.Job {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for job.Status == model.Queued || job.Status == model.Running {
		select {
		case <-ctx.Done():
			return job
		case <-ticker.C:
			current, err := h.store.Job(ctx, job.ID)
			if err != nil {
				return job
			}
			job = current
		}
	}
	return job
}
