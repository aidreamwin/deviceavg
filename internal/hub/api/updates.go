package api

import (
	"errors"
	"net/http"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

func (h handlers) hubUpdate(c *gin.Context) {
	transport.Write(c.Writer, http.StatusOK, h.updater.Status(c.Request.Context()))
}

func (h handlers) applyHub(c *gin.Context) {
	version, ok := readVersion(c)
	if !ok {
		return
	}
	if h.updater == nil {
		fail(c, http.StatusConflict, "local updater is disabled")
		return
	}
	reply, err := h.updater.Apply(c.Request.Context(), model.ApplyUpdate{ID: local.Random(12), Version: version})
	if err != nil {
		var failure *transport.Error
		if errors.As(err, &failure) {
			fail(c, failure.Status, failure.Message)
		} else {
			fail(c, http.StatusServiceUnavailable, "local updater is unavailable")
		}
		return
	}
	transport.Write(c.Writer, http.StatusAccepted, reply)
}

func (h handlers) applyRunner(c *gin.Context) {
	version, ok := readVersion(c)
	if !ok {
		return
	}
	value, err := h.store.AddJob(c.Request.Context(), c.Param("id"), model.Upgrade, model.Direct, "", version)
	respond(c, http.StatusCreated, value, err)
}

func readVersion(c *gin.Context) (string, bool) {
	var input struct {
		Version string `json:"version"`
	}
	if !readJSON(c, &input, 1024) {
		return "", false
	}
	if !model.ValidName(input.Version) {
		fail(c, http.StatusBadRequest, "invalid version")
		return "", false
	}
	return input.Version, true
}
