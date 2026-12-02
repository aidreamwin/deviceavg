package updater

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/release"
	"deviceavg/internal/transport"
	"deviceavg/internal/updateipc"
)

type Config struct {
	Role           string `json:"role"`
	Repo           string `json:"repo"`
	PublicKey      string `json:"public_key,omitempty"`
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
	stop       func(context.Context) error
	restart    func(context.Context) error
}

func Serve(ctx context.Context, cfg Config) error {
	if (cfg.Role != "hub" && cfg.Role != "runner") || !release.ValidVersion(cfg.InitialVersion) ||
		filepath.Base(cfg.Binary) != release.Executable(cfg.Role) {
		return errors.New("updater requires a valid role, binary path and initial version")
	}
	if !filepath.IsAbs(cfg.DataDir) || !filepath.IsAbs(cfg.Binary) ||
		(cfg.PublicKey != "" && !filepath.IsAbs(cfg.PublicKey)) {
		return errors.New("updater paths must be absolute")
	}
	key, _, err := readReleaseKey(cfg.PublicKey)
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
		backup: cfg.Binary + ".previous", asset: release.BinaryAsset(cfg.Role),
		recovering: true, requests: make(chan model.ApplyUpdate, 1),
		stop:    func(ctx context.Context) error { return stopForReplacement(ctx, cfg.Role) },
		restart: func(ctx context.Context) error { return restartService(ctx, cfg.Role) },
	}
	if err := m.open(); err != nil {
		return err
	}

	listener, err := updateipc.Listen(cfg.Socket, cfg.Role)
	if err != nil {
		return err
	}
	defer listener.Close()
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
	if err := local.Ready(ctx); err != nil {
		cancel()
		_ = server.Close()
		workers.Wait()
		return err
	}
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

func readReleaseKey(path string) (ed25519.PublicKey, []byte, error) {
	if path == "" {
		return nil, nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	key, err := release.PublicKey(data)
	return key, data, err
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
	if !release.ValidVersion(m.state.Current) ||
		release.IsMainVersion(m.state.Current) != release.IsMainVersion(m.config.InitialVersion) {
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
	if !model.ValidID(request.ID) || !release.ValidVersion(request.Version) {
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
		transport.Fail(w, 409, "requested version is unavailable or an update is already running")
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
	tag := ""
	if release.IsMainVersion(m.config.InitialVersion) {
		tag = release.MainTag
	}
	for {
		timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
		manifest, err := m.source.Load(timeout, tag)
		cancel()
		if err == nil && !manifest.HasBinary(m.asset) {
			err = fmt.Errorf("release has no %s asset", m.asset)
		}
		m.mu.Lock()
		if err != nil {
			m.checkErr = err.Error()
		} else {
			m.latest, m.checkErr = manifest.Version, ""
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
	if err := m.stopForSwap(ctx); err != nil {
		m.rollback(err, true)
		return
	}
	if err := os.Link(m.config.Binary, m.backup); err != nil {
		m.rollback(fmt.Errorf("back up installed binary: %w", err), true)
		return
	}
	if err := local.SyncDir(filepath.Dir(m.config.Binary)); err != nil {
		m.rollback(err, true)
		return
	}
	if err := local.Replace(staged, m.config.Binary); err != nil {
		m.rollback(fmt.Errorf("install binary: %w", err), true)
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

func (m *manager) stage(ctx context.Context, version string) (string, error) {
	manifest, err := m.source.Load(ctx, version)
	if err != nil {
		return "", err
	}
	return stageBinary(ctx, m.source, manifest, m.asset, filepath.Dir(m.config.Binary))
}

func stageBinary(ctx context.Context, source *release.Source, manifest release.Manifest, asset, dir string) (path string, err error) {
	file, err := os.CreateTemp(dir, ".update-")
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, file.Close())
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	if err := source.Download(ctx, manifest, asset, file); err != nil {
		return "", err
	}
	if err := file.Chmod(0755); err != nil {
		return "", err
	}
	return file.Name(), file.Sync()
}

func (m *manager) rollback(cause error, restart bool) {
	status := "failed"
	dir := filepath.Dir(m.config.Binary)
	if backup, err := os.Stat(m.backup); err == nil {
		current, currentErr := os.Stat(m.config.Binary)
		if currentErr == nil && os.SameFile(backup, current) {
			err = os.Remove(m.backup)
		} else {
			err = m.stopForSwap(context.Background())
			if err == nil {
				err = local.Replace(m.backup, m.config.Binary)
			}
		}
		if err = errors.Join(err, local.SyncDir(dir)); err != nil {
			status, cause = "blocked", errors.Join(cause, fmt.Errorf("restore previous binary: %w", err))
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

func (m *manager) stopForSwap(ctx context.Context) error {
	if m.stop == nil {
		return nil
	}
	return m.stop(ctx)
}

func (m *manager) cleanupBackup() {
	if err := os.Remove(m.backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("remove outdated binary backup: %v", err)
	}
}
