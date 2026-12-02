package hub

import (
	"context"
	"crypto/tls"
	"embed"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/store"
	"deviceavg/internal/transport"
	"deviceavg/internal/updateclient"
)

//go:embed web
var assets embed.FS

type hub struct {
	store   *store.Store
	config  config.Hub
	updater *updateclient.Client
}

func Serve(ctx context.Context, cfg config.Hub) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return err
	}
	lock, err := local.Lock(filepath.Join(cfg.DataDir, "hub.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()

	database, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer database.Close()
	instance := &hub{store: database, config: cfg, updater: updateclient.New(cfg.UpdateSocket)}

	server := &http.Server{
		Handler:           instance.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       12 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 * 1024,
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	errs := make(chan error, 1)
	if cfg.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return err
		}
		server.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		go func() { errs <- server.ServeTLS(listener, "", "") }()
	} else {
		go func() { errs <- server.Serve(listener) }()
	}
	defer server.Close()
	if err := local.Ready(); err != nil {
		return err
	}
	log.Printf("DeviceAVG Hub %s listening on %s", model.Version, listener.Addr())
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			grace, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			return server.Shutdown(grace)
		case err := <-errs:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-prune.C:
			if err := database.Prune(ctx); err != nil {
				log.Printf("prune: %v", err)
			}
		}
	}
}

func (h *hub) handler() http.Handler {
	mux := http.NewServeMux()
	web, err := fs.Sub(assets, "web")
	if err != nil {
		panic(err)
	}
	files := http.FileServerFS(web)
	for _, route := range []string{"GET /{$}", "GET /app.js", "GET /style.css"} {
		mux.Handle(route, files)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		transport.Write(w, 200, map[string]string{"status": "ok", "version": model.Version})
	})
	mux.HandleFunc("POST /api/v1/login", h.login)
	mux.HandleFunc("POST /api/v1/runner/enroll", h.enroll)
	mux.HandleFunc("POST /api/v1/runner/sync", h.sync)
	mux.HandleFunc("GET /api/v1/session", h.admin(func(w http.ResponseWriter, _ *http.Request) {
		transport.Write(w, 200, map[string]string{"version": model.Version})
	}))
	mux.HandleFunc("POST /api/v1/logout", h.admin(h.logout))
	mux.HandleFunc("GET /api/v1/runners", h.admin(h.runners))
	mux.HandleFunc("POST /api/v1/enrollments", h.admin(h.ticket))
	mux.HandleFunc("GET /api/v1/runners/{id}/metrics", h.admin(h.history))
	mux.HandleFunc("GET /api/v1/jobs", h.admin(h.jobs))
	mux.HandleFunc("POST /api/v1/jobs", h.admin(h.addJob))
	mux.HandleFunc("GET /api/v1/jobs/{id}", h.admin(h.job))
	mux.HandleFunc("GET /api/v1/updates/hub", h.admin(h.hubUpdate))
	mux.HandleFunc("POST /api/v1/updates/hub", h.admin(h.applyHub))
	mux.HandleFunc("POST /api/v1/runners/{id}/update", h.admin(h.applyRunner))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		if r.URL.Path == "/" || r.URL.Path == "/app.js" || r.URL.Path == "/style.css" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		mux.ServeHTTP(w, r)
	})
}
