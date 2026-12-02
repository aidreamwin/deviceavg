package local

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

func RunService(ctx context.Context, name, dataDir string, run func(context.Context) error) error {
	service, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !service {
		return run(ctx)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dataDir, "service.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	output := log.Writer()
	log.SetOutput(file)
	defer log.SetOutput(output)
	return svc.Run(name, serviceHandler{ctx, run})
}

func notifySupervisor() error { return nil }

func ServiceSID(name string) (*windows.SID, error) {
	sid, _, _, err := windows.LookupSID("", "NT SERVICE\\"+name)
	return sid, err
}

type serviceHandler struct {
	ctx context.Context
	run func(context.Context) error
}

func (h serviceHandler) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	current := svc.Status{State: svc.StartPending, CheckPoint: 1, WaitHint: 5000}
	changes <- current
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	ticks := time.NewTicker(2 * time.Second)
	defer ticks.Stop()

	started := make(chan struct{})
	ready := (<-chan struct{})(started)
	var once sync.Once
	ctx = context.WithValue(ctx, readyKey{}, func() { once.Do(func() { close(started) }) })
	done := make(chan error, 1)
	go func() { done <- h.run(ctx) }()
	for {
		select {
		case <-ready:
			ready = nil
			if current.State == svc.StartPending {
				current = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
				changes <- current
			}
		case change, open := <-requests:
			if !open {
				requests = nil
			}
			switch change.Cmd {
			case svc.Interrogate:
				changes <- current
			case svc.Stop, svc.Shutdown:
				current = svc.Status{State: svc.StopPending, CheckPoint: 1, WaitHint: 5000}
				changes <- current
				cancel()
			}
		case <-ticks.C:
			if current.State == svc.StartPending || current.State == svc.StopPending {
				current.CheckPoint++
				changes <- current
			}
		case err := <-done:
			if err != nil {
				log.Printf("service stopped: %v", err)
				return true, 1
			}
			return false, 0
		}
	}
}
