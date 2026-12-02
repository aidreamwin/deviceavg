package runner

import (
	"os"
	"os/exec"
)

func prepareCommand(cmd *exec.Cmd) {
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + os.TempDir(), "TMP=" + os.TempDir()}
}
