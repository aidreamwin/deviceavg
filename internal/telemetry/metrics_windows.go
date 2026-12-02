package telemetry

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"deviceavg/internal/config"
	"deviceavg/internal/model"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var kernel32 = windows.NewLazySystemDLL("kernel32.dll")
var getSystemTimes = kernel32.NewProc("GetSystemTimes")
var globalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")

func cpuCounters() (counters, bool) {
	var idle, kernel, user uint64
	ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	total := kernel + user
	return counters{total - idle, total}, ok != 0 && total >= idle
}

type memoryStatus struct {
	Length, Load                               uint32
	TotalPhys, AvailPhys, TotalPage, AvailPage uint64
	TotalVirtual, AvailVirtual, AvailExtended  uint64
}

func memoryUsage() *model.Usage {
	var state memoryStatus
	state.Length = uint32(unsafe.Sizeof(state))
	ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&state)))
	if ok == 0 || state.TotalPhys == 0 || state.AvailPhys > state.TotalPhys {
		return nil
	}
	return &model.Usage{Used: state.TotalPhys - state.AvailPhys, Total: state.TotalPhys}
}

func diskUsage() *model.Usage {
	drive := os.Getenv("SystemDrive")
	if drive == "" {
		drive = "C:"
	}
	path, err := windows.UTF16PtrFromString(drive + "\\")
	if err != nil {
		return nil
	}
	var total, free uint64
	if err := windows.GetDiskFreeSpaceEx(path, nil, &total, &free); err != nil || total == 0 || free > total {
		return nil
	}
	return &model.Usage{Used: total - free, Total: total}
}

func defaultNPU() []config.NPU { return nil }

func platform() (device, cpu, release, kernel, machine string) {
	firmware := registryValues(`HARDWARE\DESCRIPTION\System\BIOS`, "SystemManufacturer", "SystemProductName")
	if firmware["SystemProductName"] != "" {
		device = strings.TrimSpace(firmware["SystemManufacturer"] + " " + firmware["SystemProductName"])
	}
	proc := registryValues(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`, "ProcessorNameString")["ProcessorNameString"]
	if proc != "" {
		cpu = fmt.Sprintf("%s (%d logical)", proc, runtime.NumCPU())
	}
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE|registry.WOW64_64KEY); err == nil {
		defer key.Close()
		edition, _, _ := key.GetStringValue("EditionID")
		display, _, _ := key.GetStringValue("DisplayVersion")
		build, _, _ := key.GetStringValue("CurrentBuild")
		ubr, _, err := key.GetIntegerValue("UBR")
		if edition != "" && build != "" && err == nil {
			release = edition + "/" + display
			kernel = build + "." + strconv.FormatUint(ubr, 10)
		}
	}
	machine = registryValues(`SOFTWARE\Microsoft\Cryptography`, "MachineGuid")["MachineGuid"]
	return
}

func registryValues(path string, names ...string) map[string]string {
	result := make(map[string]string, len(names))
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return result
	}
	defer key.Close()
	for _, name := range names {
		value, _, _ := key.GetStringValue(name)
		result[name] = strings.TrimSpace(value)
	}
	return result
}
