package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
)

type command struct {
	config.Command
	hash string
}

func catalog(configured []config.Command) ([]model.Action, map[string]command, error) {
	actions := []model.Action{{ID: "system-info", Label: "采集设备快照", Revision: local.Hash("system-info-v1")}}
	commands := make(map[string]command, len(configured))
	for _, cfg := range configured {
		digest, err := executableDigest(cfg.Executable)
		if err != nil {
			return nil, nil, fmt.Errorf("command %s: %w", cfg.ID, err)
		}
		version, err := json.Marshal([]any{cfg.ID, cfg.Executable, cfg.Args, cfg.TimeoutSeconds, cfg.Revision, digest})
		if err != nil {
			return nil, nil, err
		}
		actions = append(actions, model.Action{ID: cfg.ID, Label: cfg.Label, Revision: local.Hash(string(version))})
		commands[cfg.ID] = command{Command: cfg, hash: digest}
	}
	return actions, commands, nil
}

func executableDigest(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("expected a regular executable file at %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func runCommand(ctx context.Context, job model.Job, cmdSpec command) model.Result {
	digest, err := executableDigest(cmdSpec.Executable)
	if err != nil || digest != cmdSpec.hash {
		return failed(job.ID, "local executable changed or is inaccessible, reload the Runner configuration")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cmdSpec.TimeoutSeconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmdSpec.Executable, cmdSpec.Args...)
	cmd.Dir = filepath.Dir(cmdSpec.Executable)
	return executeCommand(ctx, job.ID, cmd)
}

func executeCommand(ctx context.Context, id string, cmd *exec.Cmd) model.Result {
	cmd.WaitDelay = 2 * time.Second
	prepareCommand(cmd)
	output := &limitedOutput{}
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	result := model.Result{ID: id, Success: err == nil, Output: strings.ToValidUTF8(output.buffer.String(), "\ufffd"),
		Truncated: output.truncated, ExitCode: cmd.ProcessState.ExitCode()}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.Success, result.Error = false, "command timed out"
	} else if ctx.Err() != nil {
		result.Success, result.Error = false, "Runner stopped during execution"
	} else if err != nil {
		result.Error = err.Error()
	}
	return result
}

type limitedOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	remaining := model.OutputLimit - b.buffer.Len()
	if len(p) > remaining {
		b.truncated = true
	}
	_, _ = b.buffer.Write(p[:min(remaining, len(p))])
	return len(p), nil
}

func failed(id, message string) model.Result {
	return model.Result{ID: id, ExitCode: -1, Error: message}
}
