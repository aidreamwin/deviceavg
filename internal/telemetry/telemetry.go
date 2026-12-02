package telemetry

import (
	"io"
	"math"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"deviceavg/internal/config"
	"deviceavg/internal/local"
	"deviceavg/internal/model"
)

type counters struct {
	busy, total uint64
}

type Sampler struct {
	sources []config.NPU
	last    map[string]counters
}

func New(sources []config.NPU) *Sampler {
	if len(sources) == 0 {
		sources = defaultNPU()
	}
	return &Sampler{sources: sources, last: make(map[string]counters)}
}

func (s *Sampler) Sample() *model.Sample {
	cpu, valid := cpuCounters()
	value := &model.Sample{
		At: time.Now().UnixMilli(), CPU: s.delta("", cpu, valid),
		Memory: memoryUsage(), Disk: diskUsage(), NPU: s.npu(),
	}
	return value
}

func (s *Sampler) delta(key string, current counters, valid bool) *float64 {
	if !valid {
		delete(s.last, key)
		return nil
	}
	previous, ok := s.last[key]
	s.last[key] = current
	if !ok || current.total <= previous.total || current.busy < previous.busy {
		return nil
	}
	percentage := float64(current.busy-previous.busy) * 100 / float64(current.total-previous.total)
	percentage = math.Min(100, percentage)
	return &percentage
}

var rockchipCore = regexp.MustCompile(`(?i)Core([0-9]+):\s*([0-9.]+)%`)

func (s *Sampler) npu() map[string]float64 {
	values := make(map[string]float64)
	for _, source := range s.sources {
		raw := read(source.Path)
		switch source.Format {
		case "percent", "devfreq":
			if source.Format == "devfreq" {
				raw, _, _ = strings.Cut(raw, "@")
			}
			if value, ok := percent(raw); ok {
				values[source.Name] = value
			}
		case "rockchip":
			cores := rockchipCore.FindAllStringSubmatch(raw, 32)
			for _, match := range cores {
				name := source.Name + ".core" + match[1]
				value, ok := percent(match[2])
				if ok && model.ValidName(name) && len(values) < 32 {
					values[name] = value
				}
			}
			if len(cores) == 0 {
				_, raw, _ := strings.Cut(raw, ":")
				if value, ok := percent(raw); ok {
					values[source.Name] = value
				}
			}
		case "counters":
			busy, errBusy := strconv.ParseUint(raw, 10, 64)
			total, errTotal := strconv.ParseUint(read(source.TotalPath), 10, 64)
			if value := s.delta(source.Name, counters{busy, total}, errBusy == nil && errTotal == nil); value != nil {
				values[source.Name] = *value
			}
		}
		if len(values) >= 32 {
			break
		}
	}
	return values
}

func percent(raw string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "%")), 64)
	return value, err == nil && value >= 0 && value <= 100
}

func read(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 256*1024))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.Trim(string(b), "\x00"))
}

func Identity(cfg config.Runner, fallback string) (model.Platform, string) {
	device, cpu, release, kernel, machine := platform()
	if cfg.DeviceModel != "" {
		device = strings.TrimSpace(cfg.DeviceModel)
	}
	pool := cfg.Pool
	if machine == "" {
		pool, machine = "", fallback
	}
	return model.Platform{Pool: pool, Device: device, CPU: cpu, OS: runtime.GOOS, Release: release,
		Kernel: kernel, Arch: runtime.GOARCH}, local.Hash("deviceavg-machine:" + machine)
}
