package updateclient

import (
	"context"
	"net"
	"net/http"
	"time"

	"deviceavg/internal/model"
	"deviceavg/internal/transport"
)

type Client struct {
	http *http.Client
}

func New(path string) *Client {
	if path == "" {
		return nil
	}
	dialer := &net.Dialer{Timeout: time.Second}
	client := transport.NewClient()
	client.Timeout = 3 * time.Second
	client.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", path)
	}}
	return &Client{http: client}
}

func (c *Client) Status(ctx context.Context) model.Update {
	status := model.Update{Current: model.Version, Status: "disabled"}
	if c == nil {
		return status
	}
	if err := transport.Do(ctx, c.http, http.MethodGet, "http://updater/status", "", nil, &status); err != nil {
		return model.Update{Current: model.Version, Status: "unavailable", Message: "local updater is unavailable"}
	}
	return status
}

func (c *Client) Apply(ctx context.Context, req model.ApplyUpdate) (model.Update, error) {
	var status model.Update
	err := transport.Do(ctx, c.http, http.MethodPost, "http://updater/apply", "", req, &status)
	return status, err
}
