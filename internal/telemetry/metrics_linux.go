package telemetry

import (
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"deviceavg/internal/config"
	"deviceavg/internal/model"

	"golang.org/x/sys/unix"
)

func cpuCounters() (counters, bool) {
	line, _, _ := strings.Cut(read("/proc/stat"), "\n")
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return counters{}, false
	}
	var total, idle uint64
	for i, field := range fields[1:9] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return counters{}, false
		}
		total += value
		if i == 3 || i == 4 {
			idle += value
		}
	}
	return counters{total - idle, total}, true
}

func memoryUsage() *model.Usage {
	var total, available uint64
	var foundAvailable bool
	for line := range strings.SplitSeq(read("/proc/meminfo"), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, _ = strconv.ParseUint(fields[1], 10, 64)
		case "MemAvailable:":
			value, err := strconv.ParseUint(fields[1], 10, 64)
			available, foundAvailable = value, err == nil
		}
	}
	if !foundAvailable || total == 0 || available > total {
		return nil
	}
	return &model.Usage{Used: (total - available) * 1024, Total: total * 1024}
}

func diskUsage() *model.Usage {
	var info unix.Statfs_t
	if err := unix.Statfs("/", &info); err != nil || info.Blocks == 0 || info.Bfree > info.Blocks {
		return nil
	}
	blockSize := uint64(info.Bsize)
	return &model.Usage{Used: (info.Blocks - info.Bfree) * blockSize, Total: info.Blocks * blockSize}
}

func defaultNPU() []config.NPU {
	paths, _ := filepath.Glob("/sys/class/devfreq/*npu*/load")
	var sources []config.NPU
	for _, path := range paths {
		if read(path) != "" {
			sources = append(sources, config.NPU{Name: filepath.Base(filepath.Dir(path)), Path: path, Format: "devfreq"})
		}
	}
	if len(sources) == 0 && read("/sys/kernel/debug/rknpu/load") != "" {
		sources = append(sources, config.NPU{Name: "rknpu", Path: "/sys/kernel/debug/rknpu/load", Format: "rockchip"})
	}
	return sources
}

func platform() (device, cpu, release, kernel, machine string) {
	for _, path := range []string{"/sys/firmware/devicetree/base/model", "/proc/device-tree/model", "/sys/class/dmi/id/product_name"} {
		if device = read(path); device != "" {
			break
		}
	}
	vendor := read("/sys/class/dmi/id/sys_vendor")
	if vendor != "" && device != "" {
		device = vendor + " " + device
	}
	var version unix.Utsname
	if unix.Uname(&version) == nil {
		kernel = unix.ByteSliceToString(version.Release[:]) + " " + unix.ByteSliceToString(version.Version[:])
	}
	osRelease := read("/etc/os-release")
	if osRelease == "" {
		osRelease = read("/usr/lib/os-release")
	}
	values := make(map[string]string)
	for line := range strings.SplitSeq(osRelease, "\n") {
		key, val, ok := strings.Cut(line, "=")
		if ok {
			values[key] = strings.Trim(strings.TrimSpace(val), "'\"")
		}
	}
	if values["ID"] != "" && (values["VERSION_ID"] != "" || values["BUILD_ID"] != "" || values["IMAGE_VERSION"] != "") {
		release = strings.Join([]string{
			values["ID"], values["VERSION_ID"], values["BUILD_ID"],
			values["VARIANT_ID"], values["IMAGE_ID"], values["IMAGE_VERSION"],
		}, "/")
	}
	models := make(map[string]bool)
	for line := range strings.SplitSeq(read("/proc/cpuinfo"), "\n") {
		key, value, ok := strings.Cut(line, ":")
		switch strings.TrimSpace(key) {
		case "model name", "CPU implementer", "CPU part":
			if value = strings.TrimSpace(value); ok && value != "" {
				models[value] = true
			}
		}
	}
	var names []string
	for name := range models {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) != 0 {
		cpu = fmt.Sprintf("%s (%d logical)", strings.Join(names, ", "), runtime.NumCPU())
	}
	machine = read("/etc/machine-id")
	if machine == "" {
		machine = read("/var/lib/dbus/machine-id")
	}
	return
}
