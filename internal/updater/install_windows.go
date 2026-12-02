package updater

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/release"
	"deviceavg/internal/updateipc"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

type WindowsInstall struct {
	Role, Repo, PublicKey, Tag, TicketFile string
	Hub                                    config.Hub
	Runner                                 config.Runner
}

const adminTokenPending = ".admin-token-pending"

func InstallWindows(ctx context.Context, input WindowsInstall) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run the installer from an elevated PowerShell")
	}
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return err
	}
	return installWindows(ctx, input, filepath.Join(programFiles, "DeviceAVG"))
}

func installWindows(ctx context.Context, input WindowsInstall, base string) error {
	if (input.Role != "hub" && input.Role != "runner") || !release.ValidVersion(input.Tag) {
		return errors.New("invalid Windows installation role or version")
	}
	pub, publicPEM, err := readReleaseKey(input.PublicKey)
	if err != nil {
		return err
	}
	source, err := release.GitHub(input.Repo, pub)
	if err != nil {
		return err
	}
	dir := filepath.Join(base, input.Role)
	for _, path := range []string{base, dir} {
		if err := ensureDirectory(path); err != nil {
			return err
		}
	}
	lock, err := local.Lock(filepath.Join(dir, "install.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	cfg := Config{
		Role: input.Role, Repo: input.Repo, InitialVersion: input.Tag,
		Binary: filepath.Join(dir, release.Executable(input.Role)), Socket: updateipc.Pipe(input.Role),
		DataDir: filepath.Join(dir, "updater-data"),
	}
	if len(publicPEM) != 0 {
		cfg.PublicKey = filepath.Join(dir, "release-public.pem")
	}
	updaterBinary := filepath.Join(dir, release.Executable("updater"))
	updaterConfig := filepath.Join(dir, "updater.json")
	componentConfig := filepath.Join(dir, "config.json")
	state := filepath.Join(dir, "data")

	var installed Config
	switch err := local.ReadJSON(updaterConfig, &installed); {
	case err == nil:
		if !strings.EqualFold(installed.Repo, cfg.Repo) {
			return errors.New("installed updater is pinned to another GitHub repository")
		}
		if release.IsMainVersion(installed.InitialVersion) != release.IsMainVersion(cfg.InitialVersion) {
			return errors.New("installed updater is pinned to another release channel")
		}
		existing, _, err := readReleaseKey(installed.PublicKey)
		if err != nil {
			return err
		}
		if !bytes.Equal(existing, pub) {
			return errors.New("installed updater uses a different release key")
		}
		for _, binary := range []string{cfg.Binary, updaterBinary} {
			if _, err := os.Stat(binary); err != nil {
				return fmt.Errorf("installed binary: %w", err)
			}
		}
	case errors.Is(err, os.ErrNotExist):
		// The independent updater configuration marks a completed binary installation.
	default:
		return err
	}

	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	component, err := registerWindowsService(manager, local.ComponentService(input.Role), cfg.Binary, componentConfig, "NT AUTHORITY\\LocalService")
	if err != nil {
		return err
	}
	defer component.Close()
	updater, err := registerWindowsService(manager, local.UpdaterService(input.Role), updaterBinary, updaterConfig, "LocalSystem")
	if err != nil {
		return err
	}
	defer updater.Close()
	sidType := uint32(windows.SERVICE_SID_TYPE_UNRESTRICTED)
	if err := windows.ChangeServiceConfig2(component.Handle, windows.SERVICE_CONFIG_SERVICE_SID_INFO, (*byte)(unsafe.Pointer(&sidType))); err != nil {
		return err
	}
	sid, err := local.ServiceSID(component.Name)
	if err != nil {
		return err
	}
	const administrators = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if err := setDirectoryACL(dir, administrators+"(A;OICI;0x1200a9;;;"+sid.String()+")"); err != nil {
		return err
	}
	if err := setDirectoryACL(state, administrators+"(A;OICI;0x1301bf;;;"+sid.String()+")"); err != nil {
		return err
	}
	if err := setDirectoryACL(cfg.DataDir, administrators); err != nil {
		return err
	}

	if installed.InitialVersion == "" {
		downloadCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		manifest, err := source.Load(downloadCtx, input.Tag)
		if err != nil {
			return err
		}
		if err := downloadBinary(downloadCtx, source, manifest, release.BinaryAsset(input.Role), cfg.Binary); err != nil {
			return err
		}
		if err := downloadBinary(downloadCtx, source, manifest, release.BinaryAsset("updater"), updaterBinary); err != nil {
			return err
		}
		if cfg.PublicKey != "" {
			if err := local.WriteFile(cfg.PublicKey, publicPEM, 0644); err != nil {
				return err
			}
		}
		if err := input.writeConfig(componentConfig, state, cfg.Socket); err != nil {
			return err
		}
		if err := local.CreateJSON(updaterConfig, cfg); err != nil {
			return err
		}
	} else if err := input.writeConfig(componentConfig, state, cfg.Socket); err != nil {
		return err
	}
	start, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := startService(start, updater); err != nil {
		return fmt.Errorf("%s: %w", updater.Name, err)
	}
	if err := startService(start, component); err != nil {
		return fmt.Errorf("%s: %w", component.Name, err)
	}
	fmt.Printf("DeviceAVG %s and updater are running. Configuration: %s\n", input.Role, componentConfig)
	if input.Role == "hub" {
		return printInitialAdminToken(os.Stdout, componentConfig)
	}
	return nil
}

func printInitialAdminToken(out io.Writer, configPath string) error {
	pending := filepath.Join(filepath.Dir(configPath), adminTokenPending)
	if _, err := os.Stat(pending); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	hub, err := config.Load[config.Hub](configPath)
	if err != nil {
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

func ensureDirectory(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("expected a regular installation directory at %s", path)
	}
	return nil
}

func setDirectoryACL(path, sddl string) error {
	if err := ensureDirectory(path); err != nil {
		return err
	}
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func registerWindowsService(manager *mgr.Mgr, name, binary, cfg, account string) (*mgr.Service, error) {
	args := []string{"serve", "--config", cfg}
	service, err := manager.OpenService(name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return manager.CreateService(name, binary, mgr.Config{
			DisplayName: name, StartType: mgr.StartAutomatic, ServiceStartName: account,
		}, args...)
	}
	if err != nil {
		return nil, err
	}
	c, err := service.Config()
	if err == nil {
		var command []string
		command, err = windows.DecomposeCommandLine(c.BinaryPathName)
		if err == nil && (len(command) != 4 || !strings.EqualFold(command[0], binary) ||
			command[1] != args[0] || command[2] != args[1] || !strings.EqualFold(command[3], args[2]) ||
			!strings.EqualFold(c.ServiceStartName, account)) {
			err = fmt.Errorf("service %s already exists with a different executable, configuration or account", name)
		}
	}
	if err != nil {
		_ = service.Close()
		return nil, err
	}
	return service, nil
}

func (i WindowsInstall) writeConfig(path, state, pipe string) error {
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if i.Role == "hub" {
		h := i.Hub
		h.DataDir, h.UpdateSocket, h.AdminToken = state, pipe, local.Random(32)
		if err := h.Validate(); err != nil {
			return err
		}
		if h.TLSCert != "" {
			cert, err := copyInstallFile(h.TLSCert, filepath.Join(dir, "tls.crt"))
			if err != nil {
				return err
			}
			key, err := copyInstallFile(h.TLSKey, filepath.Join(dir, "tls.key"))
			if err != nil {
				return err
			}
			h.TLSCert, h.TLSKey = cert, key
		}
		if err := local.WriteFile(filepath.Join(dir, adminTokenPending), nil, 0600); err != nil {
			return err
		}
		return local.CreateJSON(path, h)
	}
	r := i.Runner
	r.DataDir, r.UpdateSocket = state, pipe
	if err := r.Validate(); err != nil {
		return err
	}
	var err error
	if r.CAFile != "" {
		r.CAFile, err = copyInstallFile(r.CAFile, filepath.Join(dir, "hub-ca.pem"))
		if err != nil {
			return err
		}
	}
	r.EnrollmentToken, err = readEnrollment(i.TicketFile)
	if err != nil {
		return err
	}
	if !model.ValidHash(r.EnrollmentToken) {
		return errors.New("invalid one-time enrollment token")
	}
	return local.CreateJSON(path, r)
}

func copyInstallFile(from, to string) (string, error) {
	data, err := os.ReadFile(from)
	if err != nil {
		return "", err
	}
	return to, local.WriteFile(to, data, 0600)
}

func downloadBinary(ctx context.Context, source *release.Source, manifest release.Manifest, asset, target string) error {
	staged, err := stageBinary(ctx, source, manifest, asset, filepath.Dir(target))
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	return local.Replace(staged, target)
}

func readEnrollment(file string) (string, error) {
	if file != "" {
		return local.ReadToken(file)
	}
	console := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(console, &mode); err != nil {
		return "", errors.New("provide --enrollment-token-file when a console is unavailable")
	}
	if err := windows.SetConsoleMode(console, mode&^windows.ENABLE_ECHO_INPUT); err != nil {
		return "", err
	}
	defer windows.SetConsoleMode(console, mode)
	fmt.Fprint(os.Stderr, "Runner enrollment token: ")
	token, err := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Fprintln(os.Stderr)
	return strings.TrimSpace(token), err
}
