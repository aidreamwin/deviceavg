package updater

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/release"
	"deviceavg/internal/transport"
)

type Config struct {
	Role           string `json:"role"`
	Repo           string `json:"repo"`
	PublicKey      string `json:"public_key"`
	Socket         string `json:"socket"`
	DataDir        string `json:"data_dir"`
	Binary         string `json:"binary"`
	InitialVersion string `json:"initial_version"`
}

type manager struct {
	mu         sync.Mutex
	config     Config
	source     *release.Source
	state      model.Update
	stateFile  string
	backup     string
	asset      string
	latest     string
	checkErr   string
	recovering bool
	requests   chan model.ApplyUpdate
	restart    func(context.Context) error
}

func Serve(ctx context.Context, cfg Config) error {
	if runtime.GOOS != "linux" || (cfg.Role != "hub" && cfg.Role != "runner") ||
		!release.ValidTag(cfg.InitialVersion) || filepath.Base(cfg.Binary) != "deviceavg-"+cfg.Role {
		return errors.New("updater requires Linux, a valid role and a signed initial version")
	}
	for _, path := range []string{cfg.DataDir, cfg.Binary, cfg.Socket, cfg.PublicKey} {
		if !filepath.IsAbs(path) {
			return errors.New("updater paths must be absolute")
		}
	}
	keyBytes, err := os.ReadFile(cfg.PublicKey)
	if err != nil {
		return err
	}
	key, err := release.PublicKey(keyBytes)
	if err != nil {
		return err
	}
	source, err := release.GitHub(cfg.Repo, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return err
	}
	lock, err := local.Lock(filepath.Join(cfg.DataDir, "updater.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	m := &manager{config: cfg, source: source, stateFile: filepath.Join(cfg.DataDir, "update.json"),
		backup: cfg.Binary + ".previous", asset: "deviceavg-" + cfg.Role + "-linux-" + runtime.GOARCH,
		recovering: true, requests: make(chan model.ApplyUpdate, 1),
		restart: func(ctx context.Context) error { return restartService(ctx, cfg.Role) },
	}
	if err := m.open(); err != nil {
		return err
	}

	info, err := os.Lstat(cfg.Socket)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSocket == 0 {
			return errors.New("updater socket path is occupied by another file")
		}
		if err := os.Remove(cfg.Socket); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	listener, err := net.Listen("unix", cfg.Socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chmod(cfg.Socket, 0660); err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", m.statusHTTP)
	mux.HandleFunc("POST /apply", m.applyHTTP)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	workers.Go(func() { m.checkLoop(ctx) })
	workers.Go(func() {
		m.recover()
		m.mu.Lock()
		m.recovering = false
		m.mu.Unlock()
		for {
			select {
			case <-ctx.Done():
				return
			case request := <-m.requests:
				m.apply(ctx, request)
			}
		}
	})
	errs := make(chan error, 1)
	go func() { errs <- server.Serve(listener) }()
	log.Printf("DeviceAVG updater for %s listening at %s", cfg.Role, cfg.Socket)
	select {
	case <-ctx.Done():
		err = nil
	case err = <-errs:
	}
	cancel()
	_ = server.Close()
	workers.Wait()
	return err
}

func (m *manager) open() error {
	err := local.ReadJSON(m.stateFile, &m.state)
	if errors.Is(err, os.ErrNotExist) {
		m.state = model.Update{Current: m.config.InitialVersion, Status: "idle"}
		return local.CreateJSON(m.stateFile, m.state)
	}
	if err != nil {
		return err
	}
	if !release.ValidTag(m.state.Current) {
		return errors.New("invalid installed version in updater state")
	}
	return nil
}

func (m *manager) snapshot() model.Update {
	reply := m.state
	reply.CheckError = m.checkErr
	if !m.recovering && release.Newer(m.latest, reply.Current) {
		reply.Latest = m.latest
	}
	return reply
}

func (m *manager) statusHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	status := m.snapshot()
	m.mu.Unlock()
	transport.Write(w, 200, status)
}

func (m *manager) applyHTTP(w http.ResponseWriter, r *http.Request) {
	var request model.ApplyUpdate
	if !transport.Read(w, r, &request, 1024) {
		return
	}
	if !model.ValidID(request.ID) || !release.ValidTag(request.Version) {
		transport.Fail(w, 400, "invalid update request")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.recovering {
		transport.Fail(w, 503, "updater is recovering its previous state")
		return
	}
	if m.state.ID == request.ID && m.state.Target == request.Version {
		transport.Write(w, 200, m.snapshot())
		return
	}
	if m.state.Status == "applying" || m.state.Status == "blocked" || request.Version != m.latest ||
		!release.Newer(request.Version, m.state.Current) {
		transport.Fail(w, 409, "requested signed version is unavailable or an update is already running")
		return
	}
	next := model.Update{Current: m.state.Current, ID: request.ID, Target: request.Version, Status: "applying"}
	if err := m.save(next); err != nil {
		log.Printf("save update request: %v", err)
		transport.Fail(w, 500, "could not record update request")
		return
	}
	m.requests <- request
	transport.Write(w, http.StatusAccepted, m.snapshot())
}

func (m *manager) save(status model.Update) error {
	if err := local.WriteJSON(m.stateFile, status); err != nil {
		return err
	}
	m.state = status
	return nil
}

func (m *manager) checkLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
		manifest, err := m.source.Load(timeout, "")
		cancel()
		if err == nil && manifest.Assets[m.asset] == "" {
			err = fmt.Errorf("signed release has no %s asset", m.asset)
		}
		m.mu.Lock()
		if err != nil {
			m.checkErr = err.Error()
		} else {
			m.latest, m.checkErr = manifest.Tag, ""
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *manager) recover() {
	m.mu.Lock()
	state := m.state
	m.mu.Unlock()
	switch state.Status {
	case "applying", "blocked":
		m.rollback(errors.New("updater restarted during installation"), true)
	default:
		m.cleanupBackup()
	}
}

func (m *manager) apply(ctx context.Context, request model.ApplyUpdate) {
	staged, err := m.stage(ctx, request.Version)
	if err != nil {
		m.rollback(err, false)
		return
	}
	defer os.Remove(staged)
	if err := os.Link(m.config.Binary, m.backup); err != nil {
		m.rollback(fmt.Errorf("back up installed binary: %w", err), false)
		return
	}
	if err := local.SyncDir(filepath.Dir(m.config.Binary)); err != nil {
		m.rollback(err, false)
		return
	}
	if err := os.Rename(staged, m.config.Binary); err != nil {
		m.rollback(fmt.Errorf("install binary: %w", err), false)
		return
	}
	if err := local.SyncDir(filepath.Dir(m.config.Binary)); err != nil {
		m.rollback(err, true)
		return
	}
	if err := m.restart(ctx); err != nil {
		m.rollback(err, true)
		return
	}
	m.mu.Lock()
	next := m.state
	next.Current, next.Status = request.Version, "succeeded"
	err = m.save(next)
	m.mu.Unlock()
	if err != nil {
		m.rollback(err, true)
		return
	}
	m.cleanupBackup()
	log.Printf("updated %s to %s", m.config.Role, request.Version)
}

func (m *manager) stage(ctx context.Context, version string) (path string, err error) {
	manifest, err := m.source.Load(ctx, version)
	if err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(m.config.Binary), ".update-")
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, file.Close())
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	if err := m.source.Download(ctx, manifest, m.asset, file); err != nil {
		return "", err
	}
	if err := file.Chmod(0755); err != nil {
		return "", err
	}
	return file.Name(), file.Sync()
}

func restartService(ctx context.Context, role string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	unit := "deviceavg-" + role + ".service"
	data, err := exec.CommandContext(ctx, "systemctl", "restart", unit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("restart %s: %w %s", unit, err, strings.TrimSpace(string(data)))
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run()
}

func (m *manager) rollback(cause error, restart bool) {
	status := "failed"
	dir := filepath.Dir(m.config.Binary)
	// After a swap, the hard link keeps the previous executable available across a power loss.
	if _, err := os.Lstat(m.backup); err == nil {
		if err := os.Rename(m.backup, m.config.Binary); err != nil {
			status, cause = "blocked", errors.Join(cause, fmt.Errorf("restore previous binary: %w", err))
		} else {
			cause = errors.Join(cause, local.SyncDir(dir))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		status, cause = "blocked", errors.Join(cause, err)
	}
	if status != "blocked" && restart {
		if err := m.restart(context.Background()); err != nil {
			cause = errors.Join(cause, fmt.Errorf("restart previous service: %w", err))
		}
	}
	log.Printf("%s update %s: %v", m.config.Role, status, cause)
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.state
	next.Status, next.Message = status, cause.Error()
	if len(next.Message) > 1000 {
		next.Message = strings.ToValidUTF8(next.Message[:1000], "")
	}
	if err := m.save(next); err != nil {
		log.Printf("save update failure: %v", err)
		m.state.Status = "blocked"
		m.state.Message = "could not persist update recovery status"
	}
}

func (m *manager) cleanupBackup() {
	if err := os.Remove(m.backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("remove outdated binary backup: %v", err)
	}
}
