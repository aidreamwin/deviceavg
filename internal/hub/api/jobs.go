package api

import (
	"net/http"

	"deviceavg/internal/model"

	"github.com/gin-gonic/gin"
)

func (h handlers) jobs(c *gin.Context) {
	limit, ok := readLimit(c, 50, 200)
	if !ok {
		return
	}
	before, status := c.Query("before"), c.Query("status")
	if before != "" && !model.ValidID(before) {
		fail(c, http.StatusBadRequest, "invalid job cursor")
		return
	}
	switch status {
	case "", model.Queued, model.Running, model.Succeeded, model.Failed:
	default:
		fail(c, http.StatusBadRequest, "invalid job status")
		return
	}
	value, err := h.store.Jobs(c.Request.Context(), limit, before, status)
	respond(c, http.StatusOK, value, err)
}

func (h handlers) job(c *gin.Context) {
	value, err := h.store.Job(c.Request.Context(), c.Param("id"))
	respond(c, http.StatusOK, value, err)
}

func (h handlers) addJob(c *gin.Context) {
	var input struct {
		Runner string `json:"runner_id"`
		Action string `json:"action"`
		Mode   string `json:"mode"`
	}
	if !readJSON(c, &input, 2048) {
		return
	}
	if input.Mode == "" {
		input.Mode = model.Direct
	}
	if !model.ValidID(input.Runner) || !model.ValidName(input.Action) || (input.Mode != model.Direct && input.Mode != model.Pool) {
		fail(c, http.StatusBadRequest, "invalid runner, action, or mode")
		return
	}
	value, err := h.store.AddJob(c.Request.Context(), input.Runner, model.Command, input.Mode, input.Action, "")
	respond(c, http.StatusCreated, value, err)
}
