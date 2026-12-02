package local

import (
	"context"
	"net"
	"os"
)

func RunService(ctx context.Context, _, _ string, run func(context.Context) error) error {
	return run(ctx)
}

func notifySupervisor() error {
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return nil
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write([]byte("READY=1"))
	return err
}
