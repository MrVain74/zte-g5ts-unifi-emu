package hostinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir, stat string) {
	t.Helper()
	for n, c := range map[string]string{
		"uptime": "1234.56 99.0\n", "loadavg": "0.10 0.20 0.30 1/99 1\n", "stat": stat,
		"meminfo": "MemTotal:  1000 kB\nMemFree: 100 kB\nMemAvailable: 400 kB\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSample(t *testing.T) {
	dir := t.TempDir()
	s := &Sampler{Proc: dir}
	write(t, dir, "cpu 100 0 100 800 0 0 0 0 0 0\n")
	h := s.Sample()
	if h == nil || h.UptimeSec != 1234 || h.Load1 != "0.10" || h.MemUsedKB != 600 || h.MemPercent != 60 || h.CPUPercent != 0 {
		t.Fatalf("first sample wrong: %+v", h)
	}
	write(t, dir, "cpu 125 0 125 850 0 0 0 0 0 0\n") // +50 busy, +50 idle
	if h = s.Sample(); h.CPUPercent != 50 {
		t.Errorf("CPU = %v, want 50", h.CPUPercent)
	}
}

func TestSampleWithoutProc(t *testing.T) {
	if h := (&Sampler{Proc: t.TempDir()}).Sample(); h != nil {
		t.Errorf("got %+v, want nil", h)
	}
}

func TestLocalIPv4Loopback(t *testing.T) {
	ip, mask, _, err := LocalIPv4("127.0.0.1")
	if err != nil || ip != "127.0.0.1" || mask != "255.0.0.0" {
		t.Errorf("got %s %s %v", ip, mask, err)
	}
}
