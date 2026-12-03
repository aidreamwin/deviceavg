package model

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	ToolBash       = "bash"
	ToolPowerShell = "powershell"
	ToolListFiles  = "list_files"
	ToolReadFile   = "read_file"
	ToolWriteFile  = "write_file"
	ToolHeader     = "X-DeviceAVG-Tools"
	ToolBodyLimit  = 256 * 1024
	MaxToolScript  = 4096
)

type ToolInput struct {
	Script  string  `json:"script,omitempty"`
	Path    string  `json:"path,omitempty"`
	Content *string `json:"content,omitempty"`
}

func ParseTools(header string) []string {
	var tools []string
	for _, name := range strings.Split(header, ",") {
		switch name {
		case ToolBash, ToolPowerShell, ToolListFiles, ToolReadFile, ToolWriteFile:
			if !slices.Contains(tools, name) {
				tools = append(tools, name)
			}
		}
	}
	return tools
}

func (in ToolInput) Validate(name string) error {
	if name == ToolBash || name == ToolPowerShell {
		if strings.TrimSpace(in.Script) == "" || len(in.Script) > MaxToolScript ||
			!utf8.ValidString(in.Script) || strings.ContainsRune(in.Script, 0) || in.Path != "" || in.Content != nil {
			return errors.New("shell tools require a nonempty script of up to 4096 UTF-8 bytes")
		}
		return nil
	}
	switch name {
	case ToolListFiles, ToolReadFile, ToolWriteFile:
	default:
		return errors.New("unknown Runner tool")
	}
	rootAllowed := name == ToolListFiles && (in.Path == "" || in.Path == ".")
	if in.Script != "" || (!rootAllowed && (in.Path == "." || !fs.ValidPath(in.Path) ||
		len(in.Path) > 1024 || strings.ContainsAny(in.Path, "\\:\x00"))) {
		return errors.New("file tools require a path relative to the Runner workspace")
	}
	if name == ToolWriteFile {
		if in.Content == nil || len(*in.Content) > OutputLimit || !utf8.ValidString(*in.Content) {
			return errors.New("write_file requires text content of up to 32 KiB")
		}
	} else if in.Content != nil {
		return errors.New("content is only accepted by write_file")
	}
	return nil
}
