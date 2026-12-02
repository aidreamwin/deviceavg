package middleware

import (
	"log"
	"net/http"
	"runtime/debug"

	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

func Recovery() gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, _ any) {
		log.Printf("hub request panic %s %s\n%s", c.Request.Method, c.FullPath(), debug.Stack())
		c.Abort()
		if !c.Writer.Written() {
			transport.Fail(c.Writer, http.StatusInternalServerError, "hub request failed")
		}
	})
}
