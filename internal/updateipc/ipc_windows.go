package updateipc

import (
	"context"
	"errors"
	"net"
	"strings"

	"deviceavg/internal/local"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const pipePrefix = `\\.\pipe\DeviceAVG-`

func Pipe(role string) string { return pipePrefix + role }

func Dial(ctx context.Context, path string) (net.Conn, error) {
	if !strings.EqualFold(path, Pipe("hub")) && !strings.EqualFold(path, Pipe("runner")) {
		return nil, errors.New("invalid local DeviceAVG named pipe")
	}
	// Exclude FILE_CREATE_PIPE_INSTANCE and prevent server impersonation.
	const access = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	return winio.DialPipeAccessImpLevel(ctx, path, access, winio.PipeImpLevelAnonymous)
}

func Listen(path, role string) (net.Listener, error) {
	if !strings.EqualFold(path, Pipe(role)) {
		return nil, errors.New("updater must use its Windows service named pipe")
	}
	sid, err := local.ServiceSID(local.ComponentService(role))
	if err != nil {
		return nil, err
	}
	acl := "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x100083;;;" + sid.String() + ")"
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: acl})
}
