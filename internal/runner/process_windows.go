package runner

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"unicode/utf16"

	"deviceavg/internal/model"

	"golang.org/x/sys/windows"
)

const toolReadFlags = os.O_RDONLY
const toolShell = model.ToolPowerShell

func findToolShell() string {
	directory, err := windows.GetSystemDirectory()
	if err != nil {
		return ""
	}
	path := filepath.Join(directory, "WindowsPowerShell", "v1.0", "powershell.exe")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return path
	}
	return ""
}

func toolShellArgs(script string) []string {
	const outputEncoding = "[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)\n"
	var encoded []byte
	for _, value := range utf16.Encode([]rune(outputEncoding + script)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, value)
	}
	return []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded)}
}

func prepareCommand(cmd *exec.Cmd) {
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + os.TempDir(), "TMP=" + os.TempDir()}
}
