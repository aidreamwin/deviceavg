package telemetry

import (
	"os"
	"path/filepath"
	"testing"

	"deviceavg/internal/config"
)

func TestNPUSources(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	s := New([]config.NPU{
		{Name: "scalar", Format: "percent", Path: write("scalar", "28.5%")},
		{Name: "rockchip", Format: "rockchip", Path: write("cores", "NPU load: Core0:  0%, Core1:  75%,")},
		{Name: "driver", Format: "counters", Path: write("busy", "100"), TotalPath: write("total", "400")},
	})
	metrics := s.npu()
	if len(metrics) != 3 || metrics["scalar"] != 28.5 || metrics["rockchip.core1"] != 75 {
		t.Fatalf("unexpected initial NPU metrics: %v", metrics)
	}
	write("busy", "150")
	write("total", "500")
	if value := s.npu()["driver"]; value != 50 {
		t.Fatalf("want counter delta of 50%%, got %f", value)
	}
	write("busy", "1")
	write("total", "2")
	if _, ok := s.npu()["driver"]; ok {
		t.Fatal("resetting counters must not report a utilization")
	}
}
