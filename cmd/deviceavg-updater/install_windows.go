package main

import (
	"context"
	"errors"
	"flag"
	"os"

	"deviceavg/internal/config"
	"deviceavg/internal/updater"
)

func install(ctx context.Context, args []string) error {
	if len(args) == 0 || (args[0] != "hub" && args[0] != "runner") {
		return errors.New("usage: deviceavg-updater install hub|runner --repo OWNER/REPO --tag VERSION [--public-key PATH]")
	}
	input := updater.WindowsInstall{Role: args[0]}
	flags := flag.NewFlagSet("deviceavg-updater install "+input.Role, flag.ContinueOnError)
	flags.StringVar(&input.Repo, "repo", "", "GitHub release repository")
	flags.StringVar(&input.PublicKey, "public-key", "", "trusted Ed25519 public key")
	flags.StringVar(&input.Tag, "tag", "", "version pinned by the installation script")
	if input.Role == "hub" {
		flags.StringVar(&input.Hub.Listen, "listen", config.DefaultHubListen, "Hub listen address")
		flags.StringVar(&input.Hub.TLSCert, "tls-cert", "", "PEM certificate")
		flags.StringVar(&input.Hub.TLSKey, "tls-key", "", "PEM private key")
		flags.BoolVar(&input.Hub.SecureCookie, "secure-cookie", false, "HTTPS behind a reverse proxy")
	} else {
		host, _ := os.Hostname()
		input.Runner.SampleSeconds = 5
		flags.StringVar(&input.Runner.HubURL, "hub-url", "http://127.0.0.1:8080", "Hub origin")
		flags.StringVar(&input.Runner.Name, "name", host, "Runner display name")
		flags.StringVar(&input.Runner.Pool, "pool", "", "compatibility group for pooled tests")
		flags.StringVar(&input.Runner.DeviceModel, "device-model", "", "override the detected device model")
		flags.StringVar(&input.Runner.CAFile, "ca-file", "", "additional Hub PEM certificate")
		flags.StringVar(&input.TicketFile, "enrollment-token-file", "", "file containing a one-time enrollment token")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected installation arguments")
	}
	return updater.InstallWindows(ctx, input)
}
