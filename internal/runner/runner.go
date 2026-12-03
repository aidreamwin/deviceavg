package runner

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
	"deviceavg/internal/telemetry"
	"deviceavg/internal/transport"
	"deviceavg/internal/updateclient"
)

type journal struct {
	ID       string        `json:"id"`
	Secret   string        `json:"secret"`
	Hub      string        `json:"hub"`
	Enrolled bool          `json:"enrolled"`
	Active   *model.Job    `json:"active,omitempty"`
	Result   *model.Result `json:"result,omitempty"`
}

type agent struct {
	config   config.Runner
	state    journal
	path     string
	client   *http.Client
	actions  []model.Action
	commands map[string]command
	tools    runnerTools
	platform model.Platform
	machine  string
	updater  *updateclient.Client
	sample   *model.Sample
	latest   *model.Sample
	running  <-chan model.Result
}

func Serve(ctx context.Context, cfg config.Runner) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return err
	}
	lock, err := local.Lock(filepath.Join(cfg.DataDir, "runner.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()

	instance, err := open(cfg)
	if err != nil {
		return err
	}
	if err := local.Ready(ctx); err != nil {
		return err
	}
	log.Printf("DeviceAVG Runner %s connecting to %s", model.Version, cfg.HubURL)
	if cfg.Pool != "" && !instance.platform.CanPool() {
		log.Print("pool matching is unavailable because platform identity is incomplete")
	}

	taskCtx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		if instance.running != nil {
			<-instance.running
		}
	}()
	sampler := telemetry.New(cfg.NPU)
	instance.latest = sampler.Sample()
	instance.sample = instance.latest
	samples := time.NewTicker(time.Duration(cfg.SampleSeconds) * time.Second)
	defer samples.Stop()
	polls := time.NewTimer(0)
	defer polls.Stop()

	var lastError string
	var lastLog time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-samples.C:
			instance.latest = sampler.Sample()
			instance.sample = instance.latest
		case result := <-instance.running:
			instance.running = nil
			if err := instance.complete(result); err != nil {
				return err
			}
		case <-polls.C:
			networkErr, fatal := instance.poll(taskCtx)
			if fatal != nil {
				return fatal
			}
			if networkErr != nil && ctx.Err() == nil {
				if networkErr.Error() != lastError || time.Since(lastLog) >= 30*time.Second {
					log.Printf("Hub sync: %v", networkErr)
					lastError, lastLog = networkErr.Error(), time.Now()
				}
			} else if lastError != "" && ctx.Err() == nil {
				log.Print("Hub connection restored")
				lastError = ""
			}
			polls.Reset(model.PollInterval)
		}
	}
}

func open(cfg config.Runner) (*agent, error) {
	client := transport.NewClient()
	tr := http.DefaultTransport.(*http.Transport).Clone()
	client.Transport = tr
	if strings.HasPrefix(strings.ToLower(cfg.HubURL), "http://") {
		tr.Proxy = nil
	}
	if cfg.CAFile != "" {
		roots, err := x509.SystemCertPool()
		if err != nil {
			roots = x509.NewCertPool()
		}
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, err
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("ca_file does not contain a PEM certificate")
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	actions, commands, err := catalog(cfg.Commands)
	if err != nil {
		return nil, err
	}
	a := &agent{config: cfg, path: filepath.Join(cfg.DataDir, "runner.json"), client: client, actions: actions,
		commands: commands, tools: discoverTools(cfg.DataDir), updater: updateclient.New(cfg.UpdateSocket)}
	err = local.ReadJSON(a.path, &a.state)
	if errors.Is(err, os.ErrNotExist) {
		if cfg.EnrollmentToken == "" {
			return nil, errors.New("an enrollment token is required for a new Runner")
		}
		a.state = journal{ID: local.Random(12), Secret: local.Random(32), Hub: cfg.HubURL}
		err = local.CreateJSON(a.path, a.state)
	}
	if err != nil {
		return nil, err
	}
	if a.state.Hub != cfg.HubURL {
		return nil, errors.New("runner_data belongs to a different Hub URL")
	}
	if !a.state.Enrolled && cfg.EnrollmentToken == "" {
		return nil, errors.New("provide a one-time enrollment token before starting Runner")
	}
	a.platform, a.machine = telemetry.Identity(cfg, a.state.ID)
	if a.state.Active != nil && a.state.Active.Kind != model.Upgrade && a.state.Result == nil {
		if err := a.complete(failed(a.state.Active.ID, "Runner restarted before the command result was recorded")); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *agent) save(next journal) error {
	if err := local.WriteJSON(a.path, next); err != nil {
		return err
	}
	a.state = next
	return nil
}

func (a *agent) complete(result model.Result) error {
	next := a.state
	if len(result.Error) > 1024 {
		result.Error = strings.ToValidUTF8(result.Error[:1021], "")
	}
	next.Result = &result
	return a.save(next)
}

func (a *agent) poll(ctx context.Context) (networkErr, fatal error) {
	if !a.state.Enrolled {
		input := model.Enroll{ID: a.state.ID, Secret: a.state.Secret, Ticket: a.config.EnrollmentToken}
		if err := transport.Do(ctx, a.client, http.MethodPost, a.config.HubURL+"/api/v1/runner/enroll", "", input, nil); err != nil {
			return err, nil
		}
		next := a.state
		next.Enrolled = true
		if err := a.save(next); err != nil {
			return nil, err
		}
		log.Printf("enrolled Runner %s", a.state.ID)
	}
	status := a.updater.Status(ctx)
	if job := a.state.Active; job != nil && job.Kind == model.Upgrade && a.state.Result == nil {
		if err := a.progressUpdate(ctx, *job, status); err != nil {
			return nil, err
		}
	}
	input := model.Sync{
		Name: a.config.Name, Platform: a.platform, Machine: a.machine, Version: model.Version, Actions: a.actions,
		Sample: a.sample, Update: status, Result: a.state.Result,
		Ready: (a.state.Active == nil || a.state.Result != nil) && status.Status != "applying",
	}
	var reply model.SyncReply
	headers := http.Header{model.ToolHeader: {strings.Join(a.tools.names, ",")}}
	if err := transport.Do(ctx, a.client, http.MethodPost, a.config.HubURL+"/api/v1/runner/sync", a.state.Secret, input, &reply, headers); err != nil {
		return err, nil
	}
	if a.state.Result != nil && reply.Ack != a.state.Result.ID {
		return errors.New("Hub did not acknowledge the saved result"), nil
	}
	if reply.Job != nil && (!input.Ready || !model.ValidID(reply.Job.ID) || reply.Job.RunnerID != a.state.ID) {
		return errors.New("invalid task assignment from Hub"), nil
	}
	a.sample = nil
	if reply.Ack == "" && reply.Job == nil {
		return nil, nil
	}
	next := a.state
	next.Active, next.Result = reply.Job, nil
	if reply.Job != nil && reply.Job.Kind == model.Tool {
		active := *reply.Job
		active.ToolInput = nil
		next.Active = &active
	}
	if err := a.save(next); err != nil {
		return nil, err
	}
	if reply.Job != nil && reply.Job.Kind != model.Upgrade {
		return nil, a.start(ctx, *reply.Job)
	}
	return nil, nil
}

func (a *agent) start(ctx context.Context, job model.Job) error {
	if job.Kind == model.Tool {
		done := make(chan model.Result, 1)
		a.running = done
		go func() { done <- a.tools.run(ctx, job) }()
		return nil
	}
	if job.Kind != model.Command {
		return a.complete(failed(job.ID, "unsupported job type"))
	}
	valid := false
	for _, action := range a.actions {
		if action.ID == job.Action && action.Revision == job.Revision {
			valid = true
			break
		}
	}
	if !valid || (job.Mode == model.Pool && a.platform.MatchKey(job.Action, job.Revision) != job.MatchKey) {
		return a.complete(failed(job.ID, "Runner platform or local command revision changed"))
	}
	if job.Action == "system-info" {
		data, err := json.MarshalIndent(struct {
			Name     string         `json:"name"`
			Platform model.Platform `json:"platform"`
			Metrics  *model.Sample  `json:"metrics"`
		}{a.config.Name, a.platform, a.latest}, "", "  ")
		if err != nil {
			return a.complete(failed(job.ID, "could not encode system information"))
		}
		return a.complete(model.Result{ID: job.ID, Success: true, Output: string(data)})
	}
	done := make(chan model.Result, 1)
	a.running = done
	go func() { done <- runCommand(ctx, job, a.commands[job.Action]) }()
	return nil
}

func (a *agent) progressUpdate(ctx context.Context, job model.Job, status model.Update) error {
	if status.Current == job.Target && model.Version == job.Target {
		return a.complete(model.Result{ID: job.ID, Success: true, Output: "Runner updated to " + job.Target})
	}
	if a.updater == nil {
		return a.complete(failed(job.ID, "local updater is disabled"))
	}
	if status.ID == job.ID {
		switch status.Status {
		case "failed", "blocked":
			return a.complete(failed(job.ID, status.Message))
		case "applying":
			return nil
		case "succeeded":
			return a.complete(failed(job.ID, "updater installed the version, but Runner is still reporting its previous version"))
		}
	}
	if time.Since(time.UnixMilli(job.Started)) > 10*time.Minute {
		return a.complete(failed(job.ID, "updater did not accept the upgrade within ten minutes"))
	}
	if status.Status == "unavailable" || status.Status == "applying" {
		return nil
	}
	_, err := a.updater.Apply(ctx, model.ApplyUpdate{ID: job.ID, Version: job.Target})
	var failure *transport.Error
	if errors.As(err, &failure) && failure.Status >= 400 && failure.Status < 500 {
		return a.complete(failed(job.ID, failure.Message))
	}
	return nil
}
