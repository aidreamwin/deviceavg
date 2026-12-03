package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"

	"deviceavg/internal/store"
	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

func readJSON(c *gin.Context, data any, limit int64) bool {
	if transport.Read(c.Writer, c.Request, data, limit) {
		return true
	}
	c.Abort()
	return false
}

func fail(c *gin.Context, status int, message string) {
	c.Abort()
	transport.Fail(c.Writer, status, message)
}

func respond(c *gin.Context, status int, data any, err error) {
	switch {
	case err == nil:
		transport.Write(c.Writer, status, data)
	case errors.Is(err, store.ErrUnauthorized):
		fail(c, http.StatusUnauthorized, err.Error())
	case errors.Is(err, store.ErrNotFound):
		fail(c, http.StatusNotFound, "resource not found")
	case errors.Is(err, store.ErrInvalidTool):
		fail(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrConflict):
		fail(c, http.StatusConflict, err.Error())
	default:
		log.Printf("hub request: %v", err)
		fail(c, http.StatusInternalServerError, "hub request failed")
	}
}

func readLimit(c *gin.Context, fallback, max int) (int, bool) {
	raw := c.Query("limit")
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > max {
		fail(c, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", max))
		return 0, false
	}
	return value, true
}
