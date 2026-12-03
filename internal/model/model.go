package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

var Version = "dev"

const (
	PollInterval = 2 * time.Second
	OnlineWindow = 20 * time.Second
	OutputLimit  = 32 * 1024
)

var (
	namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	idPattern   = regexp.MustCompile(`^[0-9a-f]{24}$`)
	hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func ValidName(s string) bool { return namePattern.MatchString(s) }
func ValidID(s string) bool   { return idPattern.MatchString(s) }
func ValidHash(s string) bool { return hashPattern.MatchString(s) }

type Platform struct {
	Pool    string `json:"pool,omitempty"`
	Device  string `json:"device"`
	CPU     string `json:"cpu"`
	OS      string `json:"os"`
	Release string `json:"release"`
	Kernel  string `json:"kernel"`
	Arch    string `json:"arch"`
}

func (p Platform) CanPool() bool {
	return p.Pool != "" && p.Device != "" && p.CPU != "" && p.OS != "" &&
		p.Release != "" && p.Kernel != "" && p.Arch != ""
}

func (p Platform) MatchKey(action, revision string) string {
	data, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(append(data, (action + ":" + revision)...))
	return hex.EncodeToString(sum[:])
}

type Action struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Revision string `json:"revision"`
}

type Usage struct {
	Used  uint64 `json:"used_bytes"`
	Total uint64 `json:"total_bytes"`
}

type Sample struct {
	At     int64              `json:"at"`
	CPU    *float64           `json:"cpu"`
	Memory *Usage             `json:"memory"`
	Disk   *Usage             `json:"disk"`
	NPU    map[string]float64 `json:"npu"`
}

type Update struct {
	Current    string `json:"current"`
	Latest     string `json:"latest,omitempty"`
	ID         string `json:"id,omitempty"`
	Target     string `json:"target,omitempty"`
	Status     string `json:"status"`
	Message    string `json:"message,omitempty"`
	CheckError string `json:"check_error,omitempty"`
}

func (u Update) Available() bool {
	return u.Latest != "" && u.Latest != u.Current && u.Status != "applying" && u.Status != "blocked"
}

type Runner struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Platform     Platform `json:"platform"`
	Machine      string   `json:"-"`
	Version      string   `json:"version"`
	SeenAt       int64    `json:"seen_at"`
	Online       bool     `json:"online"`
	Busy         bool     `json:"busy"`
	Actions      []Action `json:"actions"`
	Tools        []string `json:"tools,omitempty"`
	Metrics      *Sample  `json:"metrics"`
	Update       Update   `json:"update"`
	UpdateQueued bool     `json:"update_queued"`
}

func (r Runner) Action(id string) (Action, bool) {
	for _, action := range r.Actions {
		if action.ID == id {
			return action, true
		}
	}
	return Action{}, false
}

const (
	Command = "command"
	Upgrade = "update"
	Tool    = "tool"
	Direct  = "direct"
	Pool    = "pool"

	Queued    = "queued"
	Running   = "running"
	Succeeded = "succeeded"
	Failed    = "failed"
)

type Job struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Mode      string     `json:"mode"`
	Reference string     `json:"reference_id"`
	RunnerID  string     `json:"runner_id,omitempty"`
	Pool      string     `json:"pool,omitempty"`
	Action    string     `json:"action,omitempty"`
	Revision  string     `json:"revision,omitempty"`
	MatchKey  string     `json:"compatibility_key,omitempty"`
	Machine   string     `json:"-"`
	Target    string     `json:"target,omitempty"`
	Status    string     `json:"status"`
	Created   int64      `json:"created_at"`
	Started   int64      `json:"started_at,omitempty"`
	Finished  int64      `json:"finished_at,omitempty"`
	Result    *Result    `json:"result,omitempty"`
	ToolInput *ToolInput `json:"tool_input,omitempty"`
}

type Result struct {
	ID        string `json:"id"`
	Success   bool   `json:"success"`
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output"`
	Error     string `json:"error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type Enroll struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
	Ticket string `json:"ticket"`
}

type Sync struct {
	Name     string   `json:"name"`
	Platform Platform `json:"platform"`
	Machine  string   `json:"machine"`
	Version  string   `json:"version"`
	Actions  []Action `json:"actions"`
	Tools    []string `json:"-"`
	Sample   *Sample  `json:"sample,omitempty"`
	Update   Update   `json:"update"`
	Ready    bool     `json:"ready"`
	Result   *Result  `json:"result,omitempty"`
}

type SyncReply struct {
	Ack string `json:"ack,omitempty"`
	Job *Job   `json:"job,omitempty"`
}

type ApplyUpdate struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

func (s Sync) Validate() error {
	if s.Name == "" || len(s.Name) > 128 || !ValidHash(s.Machine) || len(s.Version) > 64 {
		return fmt.Errorf("invalid runner identity")
	}
	p := s.Platform
	if p.Pool != "" && !ValidName(p.Pool) {
		return fmt.Errorf("invalid pool name")
	}
	for _, item := range []string{p.Device, p.CPU, p.OS, p.Release, p.Kernel, p.Arch} {
		if len(item) > 256 {
			return fmt.Errorf("platform field exceeds 256 bytes")
		}
	}
	if len(s.Actions) > 64 {
		return fmt.Errorf("too many actions")
	}
	seen := make(map[string]bool)
	for _, action := range s.Actions {
		if !ValidName(action.ID) || seen[action.ID] || !ValidHash(action.Revision) ||
			action.Label == "" || len(action.Label) > 128 {
			return fmt.Errorf("invalid action catalog")
		}
		seen[action.ID] = true
	}
	if s.Sample != nil {
		if s.Sample.At <= 0 {
			return fmt.Errorf("invalid sample timestamp")
		}
		if s.Sample.CPU != nil && (*s.Sample.CPU < 0 || *s.Sample.CPU > 100) {
			return fmt.Errorf("invalid CPU utilization")
		}
		for _, u := range []*Usage{s.Sample.Memory, s.Sample.Disk} {
			if u != nil && (u.Total == 0 || u.Used > u.Total) {
				return fmt.Errorf("invalid capacity")
			}
		}
		if len(s.Sample.NPU) > 32 {
			return fmt.Errorf("too many NPU metrics")
		}
		for name, load := range s.Sample.NPU {
			if !ValidName(name) || load < 0 || load > 100 {
				return fmt.Errorf("invalid NPU utilization")
			}
		}
	}
	if s.Result != nil && (!ValidID(s.Result.ID) || len(s.Result.Output) > OutputLimit*3 || len(s.Result.Error) > 1024) {
		return fmt.Errorf("invalid task result")
	}
	return nil
}
