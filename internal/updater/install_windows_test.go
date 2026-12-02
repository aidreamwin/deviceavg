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
	summary := "DeviceAVG Hub and updater are running.\n" +
		"Open the Hub console at http://127.0.0.1:8080\n" +
		"Sign in with the admin_token from " + configPath + "\n"
	var terminal bytes.Buffer
	if err := PrintHubInstallSummary(&terminal, configPath); err != nil {
		t.Fatal(err)
	}
	if terminal.String() != summary+"admin_token="+hub.AdminToken+"\n" {
		t.Fatal("installer did not display the Hub address and initial admin token")
	}

	writeConfig()
	terminal.Reset()
	if err := PrintHubInstallSummary(&terminal, configPath); err != nil {
		t.Fatal(err)
	}
	if terminal.String() != summary {
		t.Fatal("rerun did not display the Hub address without reprinting the token")
	}
}
