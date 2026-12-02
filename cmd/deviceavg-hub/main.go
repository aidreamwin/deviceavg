package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"deviceavg/internal/config"
	"deviceavg/internal/hub"
	"deviceavg/internal/local"
	"deviceavg/internal/model"

	"github.com/gin-gonic/gin"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println(model.Version)
		return nil
	}
	if len(args) == 0 || (args[0] != "init" && args[0] != "serve") {
		return errors.New("usage: deviceavg-hub init|serve --config PATH")
	}
	flags := flag.NewFlagSet("deviceavg-hub "+args[0], flag.ContinueOnError)
	path := flags.String("config", ".local/hub.json", "path to Hub configuration")
	var c config.Hub
	if args[0] == "init" {
		flags.StringVar(&c.Listen, "listen", config.DefaultHubListen, "address to listen on")
		flags.StringVar(&c.DataDir, "data-dir", "", "directory for the Hub database")
		flags.StringVar(&c.TLSCert, "tls-cert", "", "PEM certificate")
		flags.StringVar(&c.TLSKey, "tls-key", "", "PEM private key")
		flags.BoolVar(&c.SecureCookie, "secure-cookie", false, "require HTTPS for browser sessions behind a reverse proxy")
		flags.StringVar(&c.UpdateSocket, "update-socket", "", "local updater socket")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if args[0] == "serve" {
		cfg, err := config.Load[config.Hub](*path)
		if err != nil {
			return err
		}
		if os.Getenv(gin.EnvGinMode) == "" {
			gin.SetMode(gin.ReleaseMode)
		}
		return local.RunService(ctx, local.ComponentService("hub"), cfg.DataDir, func(ctx context.Context) error {
			return hub.Serve(ctx, cfg)
		})
	}
	if c.DataDir == "" {
		dir, err := filepath.Abs(filepath.Join(filepath.Dir(*path), "hub-data"))
		if err != nil {
			return err
		}
		c.DataDir = dir
	}
	c.AdminToken = local.Random(32)
	if err := c.Validate(); err != nil {
		return err
	}
	if err := local.CreateJSON(*path, c); err != nil {
		return err
	}
	fmt.Printf("Hub configuration and admin token saved to %s\n", *path)
	return nil
}
