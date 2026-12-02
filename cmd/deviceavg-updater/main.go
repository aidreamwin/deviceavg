package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"deviceavg/internal/config"
	"deviceavg/internal/model"
	"deviceavg/internal/updater"
)

func main() {
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println(model.Version)
		return nil
	}
	if len(args) == 0 || args[0] != "serve" {
		return errors.New("usage: deviceavg-updater serve --config PATH")
	}
	flags := flag.NewFlagSet("deviceavg-updater serve", flag.ContinueOnError)
	path := flags.String("config", "", "path to updater configuration")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" || flags.NArg() != 0 {
		return errors.New("--config is required")
	}
	cfg, err := config.Load[updater.Config](*path)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return updater.Serve(ctx, cfg)
}
