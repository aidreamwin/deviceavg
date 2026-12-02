package hub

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
	"deviceavg/internal/transport"
)

const sessionCookie = "deviceavg_session"
const sessionDuration = 12 * time.Hour

func bearer(r *http.Request) string {
	prefix, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(prefix, "Bearer") {
		return ""
	}
	return token
}

func (h *hub) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.validAdmin(bearer(r)) {
			next(w, r)
			return
		}
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || !h.validSession(cookie.Value) {
			transport.Fail(w, http.StatusUnauthorized, "administrator authentication required")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-DeviceAVG-Request") != "1" {
			transport.Fail(w, http.StatusForbidden, "missing browser request header")
			return
		}
		next(w, r)
	}
}

func (h *hub) validAdmin(token string) bool {
	return subtle.ConstantTimeCompare([]byte(h.config.AdminToken), []byte(token)) == 1
}

func (h *hub) signature(value string) string {
	mac := hmac.New(sha256.New, []byte(h.config.AdminToken))
	_, _ = mac.Write([]byte("deviceavg-session:" + value))
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *hub) validSession(value string) bool {
	payload, sig, ok := strings.Cut(value, ".")
	if !ok || len(sig) != 64 || !hmac.Equal([]byte(h.signature(payload)), []byte(sig)) {
		return false
	}
	expires, _, _ := strings.Cut(payload, ":")
	unix, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && unix > time.Now().Unix()
}

func (h *hub) login(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-DeviceAVG-Request") != "1" {
		transport.Fail(w, http.StatusForbidden, "missing browser request header")
		return
	}
	var input struct {
		Token string `json:"token"`
	}
	if !transport.Read(w, r, &input, 1024) {
		return
	}
	if !h.validAdmin(input.Token) {
		transport.Fail(w, http.StatusUnauthorized, "invalid administrator token")
		return
	}
	until := time.Now().Add(sessionDuration)
	payload := strconv.FormatInt(until.Unix(), 10) + ":" + local.Random(12)
	h.setCookie(w, r, payload+"."+h.signature(payload), int(sessionDuration.Seconds()))
	transport.Write(w, 200, map[string]bool{"ok": true})
}

func (h *hub) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, MaxAge: maxAge, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || h.config.SecureCookie,
	})
}

func (h *hub) logout(w http.ResponseWriter, r *http.Request) {
	h.setCookie(w, r, "", -1)
	transport.Write(w, 200, map[string]bool{"ok": true})
}
