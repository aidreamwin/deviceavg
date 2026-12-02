package local

import (
	"context"
)

type readyKey struct{}

func Ready(ctx context.Context) error {
	if notify, ok := ctx.Value(readyKey{}).(func()); ok {
		notify()
	}
	return notifySupervisor()
}

func ComponentService(role string) string { return "DeviceAVG-" + role }
func UpdaterService(role string) string   { return "DeviceAVG-updater-" + role }
