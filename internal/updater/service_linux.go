package updater

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func stopForReplacement(context.Context, string) error {
	// Linux can replace a running executable without stopping the service first.
	return nil
}

func restartService(ctx context.Context, role string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	unit := "deviceavg-" + role + ".service"
	data, err := exec.CommandContext(ctx, "systemctl", "restart", unit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("restart %s: %w %s", unit, err, strings.TrimSpace(string(data)))
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run()
}
