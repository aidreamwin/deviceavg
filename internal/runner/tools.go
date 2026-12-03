package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
)

type runnerTools struct {
	workspace string
	shell     string
	names     []string
}

func discoverTools(dataDir string) runnerTools {
	tools := runnerTools{
		workspace: filepath.Join(dataDir, "workspace"),
		shell:     findToolShell(),
	}
	if tools.shell != "" {
		tools.names = append(tools.names, toolShell)
	}
	tools.names = append(tools.names, model.ToolListFiles, model.ToolReadFile, model.ToolWriteFile)
	return tools
}

func (tools runnerTools) run(ctx context.Context, job model.Job) model.Result {
	input := job.ToolInput
	if input == nil || job.Mode != model.Direct {
		return failed(job.ID, "invalid Runner tool request")
	}
	if err := input.Validate(job.Action); err != nil {
		return failed(job.ID, err.Error())
	}
	if err := os.MkdirAll(tools.workspace, 0700); err != nil {
		return failed(job.ID, err.Error())
	}
	dir, err := os.Lstat(tools.workspace)
	if err != nil || !dir.IsDir() {
		return failed(job.ID, "Runner workspace must be a directory")
	}
	if job.Action == model.ToolBash || job.Action == model.ToolPowerShell {
		if job.Action != toolShell || tools.shell == "" {
			return failed(job.ID, "requested shell is unavailable on this Runner")
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, tools.shell, toolShellArgs(input.Script)...)
		cmd.Dir = tools.workspace
		return executeCommand(ctx, job.ID, cmd)
	}

	path := input.Path
	if path == "" {
		path = "."
	}
	path, err = filepath.Localize(path)
	if err != nil {
		return failed(job.ID, "path is not valid on this Runner")
	}
	root, err := os.OpenRoot(tools.workspace)
	if err != nil {
		return failed(job.ID, err.Error())
	}
	defer root.Close()
	if info, err := root.Stat("."); err != nil || !os.SameFile(dir, info) {
		return failed(job.ID, "Runner workspace changed while opening it")
	}
	result := model.Result{ID: job.ID, Success: true}
	if job.Action == model.ToolWriteFile {
		if err := writeWorkspaceFile(root, path, *input.Content); err != nil {
			return failed(job.ID, err.Error())
		}
		result.Output = fmt.Sprintf("Wrote %d bytes to %s", len(*input.Content), input.Path)
		return result
	}
	file, err := root.OpenFile(path, toolReadFlags, 0)
	if err != nil {
		return failed(job.ID, err.Error())
	}
	defer file.Close()
	var output limitedOutput
	if err := readWorkspaceFile(file, job.Action, &output); err != nil {
		return failed(job.ID, err.Error())
	}
	result.Output = strings.ToValidUTF8(output.buffer.String(), "\ufffd")
	result.Truncated = output.truncated
	return result
}

func readWorkspaceFile(file *os.File, action string, output *limitedOutput) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if action == model.ToolReadFile {
		if !info.Mode().IsRegular() {
			return errors.New("path does not name a regular file")
		}
		_, err := io.Copy(output, io.LimitReader(file, model.OutputLimit+1))
		return err
	}
	if !info.IsDir() {
		return errors.New("path does not name a directory")
	}
	const maxEntries = 256
	entries, err := file.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	for _, entry := range entries[:min(len(entries), maxEntries)] {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		fmt.Fprintln(output, name)
	}
	output.truncated = output.truncated || len(entries) > maxEntries
	return nil
}

func writeWorkspaceFile(root *os.Root, path, content string) error {
	parent := filepath.Dir(path)
	if err := root.MkdirAll(parent, 0700); err != nil {
		return err
	}
	perm := os.FileMode(0600)
	if info, err := root.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("destination must be a regular file")
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	staged := filepath.Join(parent, ".deviceavg-write-"+local.Random(12))
	file, err := root.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	defer root.Remove(staged)
	_, writeErr := file.WriteString(content)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return root.Rename(staged, path)
}
