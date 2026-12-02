package updater

import (
	"bytes"
	"path/filepath"
	"testing"

	"deviceavg/internal/config"
)

func TestInitialHubAdminToken(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	input := WindowsInstall{Role: "hub", Hub: config.Hub{Listen: "127.0.0.1:8080"}}
	writeConfig := func() {
		t.Helper()
		if err := input.writeConfig(configPath, filepath.Join(dir, "data"), ""); err != nil {
			t.Fatal(err)
		}
	}

	writeConfig()
	hub, err := config.Load[config.Hub](configPath)
	if err != nil {
		t.Fatal(err)
	}
	// Retry configuration after an interrupted install.
	writeConfig()
	var terminal bytes.Buffer
	if err := printInitialAdminToken(&terminal, configPath); err != nil {
		t.Fatal(err)
	}
	if terminal.String() != "admin_token="+hub.AdminToken+"\n" {
		t.Fatal("installer did not display the initial Hub admin token")
	}

	writeConfig()
	terminal.Reset()
	if err := printInitialAdminToken(&terminal, configPath); err != nil {
		t.Fatal(err)
	}
	if terminal.Len() != 0 {
		t.Fatal("installer displayed the token again")
	}
}
