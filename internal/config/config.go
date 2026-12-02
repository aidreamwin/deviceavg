package config

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/transport"
)

const DefaultHubListen = "0.0.0.0:8080"

type Hub struct {
	Listen       string `json:"listen"`
	DataDir      string `json:"data_dir"`
	AdminToken   string `json:"admin_token"`
	TLSCert      string `json:"tls_cert,omitempty"`
	TLSKey       string `json:"tls_key,omitempty"`
	SecureCookie bool   `json:"secure_cookie,omitempty"`
	UpdateSocket string `json:"update_socket,omitempty"`
}

func (c Hub) Validate() error {
	host, port, err := net.SplitHostPort(c.Listen)
	if err != nil || port == "" {
		return errors.New("listen must include a port")
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return errors.New("both tls_cert and tls_key are required")
	}
	if c.TLSCert == "" && host != "" && !net.ParseIP(host).IsUnspecified() && !transport.LocalAddress(host) {
		return errors.New("listen requires TLS outside the local network")
	}
	if c.DataDir == "" || !model.ValidHash(c.AdminToken) {
		return errors.New("data_dir and a random 64-digit hex admin_token are required")
	}
	return nil
}

type Command struct {
	ID             string   `json:"id"`
	Label          string   `json:"label"`
	Executable     string   `json:"executable"`
	Args           []string `json:"args,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	Revision       string   `json:"revision,omitempty"`
}

type NPU struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Format    string `json:"format"`
	TotalPath string `json:"total_path,omitempty"`
}

type Runner struct {
	HubURL          string    `json:"hub_url"`
	EnrollmentToken string    `json:"enrollment_token,omitempty"`
	DataDir         string    `json:"data_dir"`
	Name            string    `json:"name"`
	Pool            string    `json:"pool,omitempty"`
	DeviceModel     string    `json:"device_model,omitempty"`
	SampleSeconds   int       `json:"sample_seconds"`
	Commands        []Command `json:"commands,omitempty"`
	NPU             []NPU     `json:"npu,omitempty"`
	UpdateSocket    string    `json:"update_socket,omitempty"`
	CAFile          string    `json:"ca_file,omitempty"`
}

func (c *Runner) Validate() error {
	var err error
	if c.HubURL, err = transport.HubURL(c.HubURL); err != nil {
		return err
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.DataDir == "" || c.Name == "" || len(c.Name) > 128 || len(c.DeviceModel) > 256 {
		return errors.New("invalid runner name, device_model, or data_dir")
	}
	if c.Pool != "" && !model.ValidName(c.Pool) {
		return errors.New("pool must be a name of up to 64 alphanumeric, dot, dash, or underscore characters")
	}
	if c.SampleSeconds < 2 || c.SampleSeconds > 60 {
		return errors.New("sample_seconds must be between 2 and 60")
	}
	if c.EnrollmentToken != "" && !model.ValidHash(c.EnrollmentToken) {
		return errors.New("invalid enrollment_token")
	}
	if len(c.Commands) > 63 || len(c.NPU) > 16 {
		return errors.New("too many local commands or NPU sources")
	}
	names := map[string]bool{"system-info": true}
	for _, command := range c.Commands {
		if !model.ValidName(command.ID) || names[command.ID] || command.Label == "" || len(command.Label) > 128 ||
			!filepath.IsAbs(command.Executable) || command.TimeoutSeconds < 1 || command.TimeoutSeconds > 86400 {
			return fmt.Errorf("invalid command %q", command.ID)
		}
		names[command.ID] = true
	}
	names = make(map[string]bool)
	for _, npu := range c.NPU {
		if !model.ValidName(npu.Name) || names[npu.Name] || !filepath.IsAbs(npu.Path) {
			return fmt.Errorf("invalid NPU source %q", npu.Name)
		}
		switch npu.Format {
		case "percent", "rockchip":
		case "counters":
			if !filepath.IsAbs(npu.TotalPath) {
				return fmt.Errorf("NPU source %q requires an absolute total_path", npu.Name)
			}
		default:
			return fmt.Errorf("invalid NPU format %q", npu.Format)
		}
		names[npu.Name] = true
	}
	return nil
}

func Load[T any](path string) (T, error) {
	var c T
	err := local.ReadJSON(path, &c)
	return c, err
}
