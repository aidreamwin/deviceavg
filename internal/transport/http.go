package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"deviceavg/internal/local"
)

type Error struct {
	Status  int    `json:"-"`
	Message string `json:"error"`
}

func (e *Error) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message) }

func Write(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func Fail(w http.ResponseWriter, status int, message string) {
	Write(w, status, Error{Message: message})
}

func BearerToken(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}

func Read(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		Fail(w, http.StatusUnsupportedMediaType, "expected application/json")
		return false
	}
	if err := local.Decode(http.MaxBytesReader(w, r.Body, limit), out); err != nil {
		Fail(w, http.StatusBadRequest, "invalid JSON request")
		return false
	}
	return true
}

func NewClient() *http.Client {
	return &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func Do(ctx context.Context, client *http.Client, method, target, token string, input, output any, headers ...http.Header) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	for _, header := range headers {
		for name, values := range header {
			for _, value := range values {
				req.Header.Add(name, value)
			}
		}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		failure := &Error{Status: res.StatusCode, Message: res.Status}
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(failure)
		return failure
	}
	if output == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64*1024))
		return nil
	}
	return local.Decode(io.LimitReader(res.Body, 2*1024*1024), output)
}

func HubURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return "", errors.New("hub_url must be an HTTP or HTTPS origin")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !LocalAddress(u.Hostname())) {
		return "", errors.New("hub_url requires HTTPS outside the local network")
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func LocalAddress(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}
