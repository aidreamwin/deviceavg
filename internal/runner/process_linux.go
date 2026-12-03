package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"deviceavg/internal/model"
)

const toolReadFlags = os.O_RDONLY | syscall.O_NONBLOCK
const toolShell = model.ToolBash

func findToolShell() string {
	for _, path := range []string{"/bin/bash", "/usr/bin/bash"} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path
		}
	}
	return ""
}

func toolShellArgs(script string) []string {
	return []string{"--noprofile", "--norc", "-c", script}
}

func prepareCommand(cmd *exec.Cmd) {
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
