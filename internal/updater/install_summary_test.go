package updater

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"deviceavg/internal/config"
)

func TestHubConsoleInstruction(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"hub.example.test"}}
	der, err := x509.CreateCertificate(rand.Reader, &cert, &cert, public, private)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(t.TempDir(), "tls.crt")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		hub  config.Hub
		url  string
	}{
		{"default", config.Hub{Listen: "127.0.0.1:8080"}, "http://127.0.0.1:8080"},
		{"custom port and IPv6", config.Hub{Listen: "[::1]:9080"}, "http://[::1]:9080"},
		{"HTTPS wildcard listener", config.Hub{Listen: "0.0.0.0:8443", TLSCert: certPath}, "https://hub.example.test:8443"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := hubConsoleInstruction(tt.hub)
			if want := "Open the Hub console at " + tt.url; err != nil || got != want {
				t.Fatalf("got %q, %v, want %q", got, err, want)
			}
		})
	}
}
