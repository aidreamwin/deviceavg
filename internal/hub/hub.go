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
	"deviceavg/internal/hub/api"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/store"
	"deviceavg/internal/updateclient"
)

//go:embed web
var assets embed.FS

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
	web, err := fs.Sub(assets, "web")
	if err != nil {
		return err
	}
	router, err := api.NewRouter(cfg, database, updateclient.New(cfg.UpdateSocket), web)
	if err != nil {
		return err
	}

	server := &http.Server{
		Handler:           router,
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
	if err := local.Ready(ctx); err != nil {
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
