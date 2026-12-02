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
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/runner"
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
		return errors.New("usage: deviceavg-runner init|serve --config PATH")
	}
	flags := flag.NewFlagSet("deviceavg-runner "+args[0], flag.ContinueOnError)
	path := flags.String("config", ".local/runner.json", "path to Runner configuration")
	var c config.Runner
	var ticketFile string
	if args[0] == "init" {
		host, _ := os.Hostname()
		flags.StringVar(&c.HubURL, "hub-url", "http://127.0.0.1:8080", "Hub origin, with HTTPS outside the local network")
		flags.StringVar(&c.Name, "name", host, "device display name")
		flags.StringVar(&c.Pool, "pool", "", "compatibility group for pooled tasks")
		flags.StringVar(&c.DeviceModel, "device-model", "", "override the detected device model")
		flags.StringVar(&c.CAFile, "ca-file", "", "additional PEM certificate for the Hub")
		flags.StringVar(&c.DataDir, "data-dir", "", "directory for Runner credentials and task journal")
		flags.StringVar(&c.UpdateSocket, "update-socket", "", "local updater socket")
		flags.IntVar(&c.SampleSeconds, "sample-seconds", 5, "telemetry sampling interval in seconds")
		flags.StringVar(&ticketFile, "enrollment-token-file", "", "path with the one-time token, or - to read stdin")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if args[0] == "serve" {
		cfg, err := config.Load[config.Runner](*path)
		if err != nil {
			return err
		}
		return local.RunService(ctx, local.ComponentService("runner"), cfg.DataDir, func(ctx context.Context) error {
			return runner.Serve(ctx, cfg)
		})
	}
	if ticketFile == "" {
		return errors.New("--enrollment-token-file is required")
	}
	var err error
	c.EnrollmentToken, err = local.ReadToken(ticketFile)
	if err != nil {
		return err
	}
	if !model.ValidHash(c.EnrollmentToken) {
		return errors.New("invalid one-time enrollment token")
	}
	if c.DataDir == "" {
		c.DataDir, err = filepath.Abs(filepath.Join(filepath.Dir(*path), "runner-data"))
		if err != nil {
			return err
		}
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if err := local.CreateJSON(*path, c); err != nil {
		return err
	}
	fmt.Printf("Runner configuration saved to %s\n", *path)
	return nil
}
