package middleware

import (
	"net"
	"net/http"

	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

func RequireLocalHTTP(c *gin.Context) {
	if c.Request.TLS != nil {
		return
	}
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil || !transport.LocalAddress(host) {
		c.Abort()
		transport.Fail(c.Writer, http.StatusForbidden, "HTTPS is required outside the local network")
	}
}
