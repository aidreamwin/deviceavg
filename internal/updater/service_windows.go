package updater

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"deviceavg/internal/local"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func stopForReplacement(ctx context.Context, role string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return withService(local.ComponentService(role), func(service *mgr.Service) error {
		status, err := service.Query()
		if err != nil || status.State == svc.Stopped {
			return err
		}
		if status.State == svc.StartPending {
			if err := waitService(ctx, service, svc.Running, svc.StartPending); err != nil {
				if current, queryErr := service.Query(); queryErr == nil && current.State == svc.Stopped {
					return nil
				}
				return err
			}
			status, err = service.Query()
			if err != nil || status.State == svc.Stopped {
				return err
			}
		}
		var process windows.Handle
		if status.ProcessId != 0 {
			process, err = windows.OpenProcess(windows.SYNCHRONIZE, false, status.ProcessId)
			if err != nil && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
				return err
			}
			if process != 0 {
				defer windows.CloseHandle(process)
			}
		}
		if status.State != svc.StopPending {
			if _, err := service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
				return err
			}
		}
		if err := waitService(ctx, service, svc.Stopped, svc.Running, svc.StopPending); err != nil {
			return err
		}
		return waitProcessExit(ctx, process)
	})
}

func restartService(ctx context.Context, role string) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	return withService(local.ComponentService(role), func(service *mgr.Service) error {
		if err := startService(ctx, service); err != nil {
			return err
		}
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		return waitService(ctx, service, svc.Running, svc.StartPending)
	})
}

func withService(name string, action func(*mgr.Service) error) error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(name)
	if err != nil {
		return err
	}
	defer service.Close()
	if err := action(service); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func startService(ctx context.Context, service *mgr.Service) error {
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State == svc.StopPending {
		if err := waitService(ctx, service, svc.Stopped, svc.StopPending); err != nil {
			return err
		}
		status.State = svc.Stopped
	}
	if status.State == svc.Stopped {
		if err := service.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
	}
	return waitService(ctx, service, svc.Running, svc.StartPending)
}

func waitService(ctx context.Context, service *mgr.Service, target svc.State, pending ...svc.State) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := service.Query()
		if err != nil {
			return err
		}
		if status.State == target {
			return nil
		}
		if !slices.Contains(pending, status.State) {
			return fmt.Errorf("service reached state %d while waiting for %d (Win32 exit %d, service exit %d)",
				status.State, target, status.Win32ExitCode, status.ServiceSpecificExitCode)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func waitProcessExit(ctx context.Context, process windows.Handle) error {
	if process == 0 {
		return nil
	}
	for {
		status, err := windows.WaitForSingleObject(process, 200)
		if err != nil {
			return err
		}
		if status == windows.WAIT_OBJECT_0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}
