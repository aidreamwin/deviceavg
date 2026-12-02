package updateipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"
)

func Dial(ctx context.Context, path string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: time.Second}
	return dialer.DialContext(ctx, "unix", path)
}

func Listen(path, _ string) (net.Listener, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("updater socket must be an absolute path")
	}
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("updater socket path is occupied by another file")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0660); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}
