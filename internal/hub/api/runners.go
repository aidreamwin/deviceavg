package api

import (
	"net/http"

	"deviceavg/internal/model"
	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

func (h handlers) enroll(c *gin.Context) {
	var input model.Enroll
	if !readJSON(c, &input, 2048) {
		return
	}
	err := h.store.Enroll(c.Request.Context(), input)
	respond(c, http.StatusOK, map[string]bool{"ok": true}, err)
}

func (h handlers) sync(c *gin.Context) {
	token := transport.BearerToken(c.Request)
	if !model.ValidHash(token) {
		fail(c, http.StatusUnauthorized, "runner authentication required")
		return
	}
	var input model.Sync
	if !readJSON(c, &input, 512*1024) {
		return
	}
	if err := input.Validate(); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	input.Tools = model.ParseTools(c.GetHeader(model.ToolHeader))
	reply, err := h.store.Sync(c.Request.Context(), token, input)
	respond(c, http.StatusOK, reply, err)
}

func (h handlers) runners(c *gin.Context) {
	value, err := h.store.Runners(c.Request.Context())
	respond(c, http.StatusOK, value, err)
}

func (h handlers) history(c *gin.Context) {
	limit, ok := readLimit(c, 180, 1200)
	if !ok {
		return
	}
	value, err := h.store.History(c.Request.Context(), c.Param("id"), limit)
	respond(c, http.StatusOK, value, err)
}
