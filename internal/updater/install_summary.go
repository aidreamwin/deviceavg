package updater

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"deviceavg/internal/config"
	"deviceavg/internal/model"
	"deviceavg/internal/transport"
)

const adminTokenPending = ".admin-token-pending"

func PrintHubInstallSummary(out io.Writer, configPath string) error {
	hub, err := config.Load[config.Hub](configPath)
	if err != nil {
		return err
	}
	instruction, err := hubConsoleInstruction(hub)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "DeviceAVG Hub and updater are running.\n%s\nSign in with the admin_token from %s\n", instruction, configPath); err != nil {
		return err
	}

	pending := filepath.Join(filepath.Dir(configPath), adminTokenPending)
	if _, err := os.Stat(pending); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if !model.ValidHash(hub.AdminToken) {
		return fmt.Errorf("could not read admin_token from %s", configPath)
	}
	if _, err := fmt.Fprintf(out, "admin_token=%s\n", hub.AdminToken); err != nil {
		return err
	}
	return os.Remove(pending)
}

func hubConsoleInstruction(hub config.Hub) (string, error) {
	host, port, err := net.SplitHostPort(hub.Listen)
	if err != nil {
		return "", err
	}
	portNumber, err := net.LookupPort("tcp", port)
	if err != nil {
		return "", err
	}
	if portNumber == 0 {
		return "Check the Hub service log for its assigned browser address.", nil
	}
	port = strconv.Itoa(portNumber)
	ipv4Only := host == "0.0.0.0"
	wildcard := ipv4Only || host == "" || host == "::"
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	scheme := "http"
	if hub.TLSCert != "" {
		scheme = "https"
		host = certificateHost(hub.TLSCert, host)
		if host == "" {
			return fmt.Sprintf("Open the Hub console over HTTPS on port %s using a hostname covered by your TLS certificate.", port), nil
		}
	}
	address := url.URL{Scheme: scheme, Host: net.JoinHostPort(host, port)}
	instruction := "Open the Hub console at " + address.String()
	if scheme == "http" && wildcard {
		for _, address := range lanAddresses(ipv4Only) {
			lan := url.URL{Scheme: scheme, Host: net.JoinHostPort(address, port)}
			instruction += "\nOpen from a LAN device at " + lan.String()
		}
	}
	return instruction, nil
}

func lanAddresses(ipv4Only bool) []string {
	interfaces, _ := net.InterfaceAddrs()
	addresses := make([]string, 0, len(interfaces))
	for _, address := range interfaces {
		ip, _, err := net.ParseCIDR(address.String())
		if err != nil || ip.IsLoopback() || !transport.LocalAddress(ip.String()) {
			continue
		}
		if ip.To4() == nil && (ipv4Only || ip.IsLinkLocalUnicast()) {
			continue
		}
		addresses = append(addresses, ip.String())
	}
	slices.Sort(addresses)
	return slices.Compact(addresses)
}

func certificateHost(path, listenerHost string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for len(data) > 0 {
		block, rest := pem.Decode(data)
		if block == nil {
			break
		}
		data = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return ""
		}
		if cert.VerifyHostname(listenerHost) == nil {
			return listenerHost
		}
		for _, name := range cert.DNSNames {
			if name != "" && !strings.Contains(name, "*") {
				return name
			}
		}
		for _, ip := range cert.IPAddresses {
			if !ip.IsUnspecified() {
				return ip.String()
			}
		}
		break
	}
	return ""
}
