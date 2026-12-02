package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/transport"

	"github.com/gin-gonic/gin"
)

const sessionCookie = "deviceavg_session"
const sessionDuration = 12 * time.Hour

type adminAuth struct {
	token        string
	secureCookie bool
}

func (a adminAuth) validAdmin(token string) bool {
	return subtle.ConstantTimeCompare([]byte(a.token), []byte(token)) == 1
}

func (a adminAuth) signature(value string) string {
	mac := hmac.New(sha256.New, []byte(a.token))
	_, _ = mac.Write([]byte("deviceavg-session:" + value))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a adminAuth) validSession(value string) bool {
	payload, sig, ok := strings.Cut(value, ".")
	if !ok || len(sig) != 64 || !hmac.Equal([]byte(a.signature(payload)), []byte(sig)) {
		return false
	}
	expires, _, _ := strings.Cut(payload, ":")
	unix, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && unix > time.Now().Unix()
}

func (a adminAuth) login(c *gin.Context) {
	var input struct {
		Token string `json:"token"`
	}
	if !readJSON(c, &input, 1024) {
		return
	}
	if !a.validAdmin(input.Token) {
		fail(c, http.StatusUnauthorized, "invalid administrator token")
		return
	}
	until := time.Now().Add(sessionDuration)
	payload := strconv.FormatInt(until.Unix(), 10) + ":" + local.Random(12)
	a.setCookie(c, payload+"."+a.signature(payload), int(sessionDuration.Seconds()))
	transport.Write(c.Writer, http.StatusOK, map[string]bool{"ok": true})
}

func (a adminAuth) setCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: sessionCookie, Value: value, MaxAge: maxAge, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: c.Request.TLS != nil || a.secureCookie,
	})
}

func (a adminAuth) logout(c *gin.Context) {
	a.setCookie(c, "", -1)
	transport.Write(c.Writer, http.StatusOK, map[string]bool{"ok": true})
}

func session(c *gin.Context) {
	transport.Write(c.Writer, http.StatusOK, map[string]string{"version": model.Version})
}
