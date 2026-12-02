package middleware

import (
	"net/http"

	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

func RequireAdmin(cookieName string, validToken, validSession func(string) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if validToken(transport.BearerToken(c.Request)) {
			return
		}
		cookie, err := c.Request.Cookie(cookieName)
		if err != nil || !validSession(cookie.Value) {
			c.Abort()
			transport.Fail(c.Writer, http.StatusUnauthorized, "administrator authentication required")
			return
		}
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			RequireBrowserRequest(c)
		}
	}
}

func RequireBrowserRequest(c *gin.Context) {
	if c.GetHeader("X-DeviceAVG-Request") != "1" {
		c.Abort()
		transport.Fail(c.Writer, http.StatusForbidden, "missing browser request header")
	}
}
