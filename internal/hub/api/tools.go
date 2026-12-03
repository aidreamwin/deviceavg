package api

import (
	"net/http"

	"deviceavg/internal/model"

	"github.com/gin-gonic/gin"
)

func (h handlers) runTool(c *gin.Context) {
	var input model.ToolInput
	if !readJSON(c, &input, model.ToolBodyLimit) {
		return
	}
	job, err := h.store.AddToolJob(c.Request.Context(), c.Param("id"), c.Param("tool"), input)
	respond(c, http.StatusCreated, job, err)
}
