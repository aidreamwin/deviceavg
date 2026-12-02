package hub

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/store"
	"deviceavg/internal/transport"
)

func (h *hub) enroll(w http.ResponseWriter, r *http.Request) {
	var input model.Enroll
	if !transport.Read(w, r, &input, 2048) {
		return
	}
	respond(w, 200, map[string]bool{"ok": true}, h.store.Enroll(r.Context(), input))
}

func (h *hub) sync(w http.ResponseWriter, r *http.Request) {
	var input model.Sync
	if !model.ValidHash(bearer(r)) {
		transport.Fail(w, 401, "runner authentication required")
		return
	}
	if !transport.Read(w, r, &input, 512*1024) {
		return
	}
	if err := input.Validate(); err != nil {
		transport.Fail(w, 400, err.Error())
		return
	}
	reply, err := h.store.Sync(r.Context(), bearer(r), input)
	respond(w, 200, reply, err)
}

func (h *hub) runners(w http.ResponseWriter, r *http.Request) {
	value, err := h.store.Runners(r.Context())
	respond(w, 200, value, err)
}

func (h *hub) ticket(w http.ResponseWriter, r *http.Request) {
	value, err := h.store.NewTicket(r.Context())
	respond(w, 201, value, err)
}

func (h *hub) history(w http.ResponseWriter, r *http.Request) {
	limit, ok := readLimit(w, r, 180, 1200)
	if !ok {
		return
	}
	value, err := h.store.History(r.Context(), r.PathValue("id"), limit)
	respond(w, 200, value, err)
}

func (h *hub) jobs(w http.ResponseWriter, r *http.Request) {
	limit, ok := readLimit(w, r, 50, 200)
	if !ok {
		return
	}
	before, status := r.URL.Query().Get("before"), r.URL.Query().Get("status")
	if before != "" && !model.ValidID(before) {
		transport.Fail(w, 400, "invalid job cursor")
		return
	}
	switch status {
	case "", model.Queued, model.Running, model.Succeeded, model.Failed:
	default:
		transport.Fail(w, 400, "invalid job status")
		return
	}
	value, err := h.store.Jobs(r.Context(), limit, before, status)
	respond(w, 200, value, err)
}

func (h *hub) job(w http.ResponseWriter, r *http.Request) {
	value, err := h.store.Job(r.Context(), r.PathValue("id"))
	respond(w, 200, value, err)
}

func (h *hub) addJob(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Runner string `json:"runner_id"`
		Action string `json:"action"`
		Mode   string `json:"mode"`
	}
	if !transport.Read(w, r, &input, 2048) {
		return
	}
	if input.Mode == "" {
		input.Mode = model.Direct
	}
	if !model.ValidID(input.Runner) || !model.ValidName(input.Action) || (input.Mode != model.Direct && input.Mode != model.Pool) {
		transport.Fail(w, 400, "invalid runner, action, or mode")
		return
	}
	value, err := h.store.AddJob(r.Context(), input.Runner, model.Command, input.Mode, input.Action, "")
	respond(w, 201, value, err)
}

func (h *hub) hubUpdate(w http.ResponseWriter, r *http.Request) {
	transport.Write(w, 200, h.updater.Status(r.Context()))
}

func (h *hub) applyHub(w http.ResponseWriter, r *http.Request) {
	version, ok := readVersion(w, r)
	if !ok {
		return
	}
	if h.updater == nil {
		transport.Fail(w, 409, "local updater is disabled")
		return
	}
	reply, err := h.updater.Apply(r.Context(), model.ApplyUpdate{ID: local.Random(12), Version: version})
	if err != nil {
		var failure *transport.Error
		if errors.As(err, &failure) {
			transport.Fail(w, failure.Status, failure.Message)
		} else {
			transport.Fail(w, 503, "local updater is unavailable")
		}
		return
	}
	transport.Write(w, http.StatusAccepted, reply)
}

func (h *hub) applyRunner(w http.ResponseWriter, r *http.Request) {
	version, ok := readVersion(w, r)
	if !ok {
		return
	}
	value, err := h.store.AddJob(r.Context(), r.PathValue("id"), model.Upgrade, model.Direct, "", version)
	respond(w, 201, value, err)
}

func readVersion(w http.ResponseWriter, r *http.Request) (string, bool) {
	var input struct {
		Version string `json:"version"`
	}
	if !transport.Read(w, r, &input, 1024) {
		return "", false
	}
	if !model.ValidName(input.Version) {
		transport.Fail(w, 400, "invalid version")
		return "", false
	}
	return input.Version, true
}

func readLimit(w http.ResponseWriter, r *http.Request, fallback, max int) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > max {
		transport.Fail(w, 400, fmt.Sprintf("limit must be between 1 and %d", max))
		return 0, false
	}
	return value, true
}

func respond(w http.ResponseWriter, status int, data any, err error) {
	switch {
	case err == nil:
		transport.Write(w, status, data)
	case errors.Is(err, store.ErrUnauthorized):
		transport.Fail(w, 401, err.Error())
	case errors.Is(err, store.ErrNotFound):
		transport.Fail(w, 404, "resource not found")
	case errors.Is(err, store.ErrConflict):
		transport.Fail(w, 409, err.Error())
	default:
		log.Printf("hub request: %v", err)
		transport.Fail(w, 500, "hub request failed")
	}
}
