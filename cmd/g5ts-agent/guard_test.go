package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runGuard(t *testing.T, script string, sig syscall.Signal, failures int) (code, cleanups int) {
	t.Helper()
	stop := make(chan os.Signal, 1)
	g := &guard{cmd: exec.Command("sh", "-c", script), retry: time.Millisecond, stop: stop}
	g.cleanup = func() error {
		cleanups++
		if cleanups <= failures {
			return errors.New("busy")
		}
		return nil
	}
	if sig != 0 {
		time.AfterFunc(300*time.Millisecond, func() { stop <- sig })
	}
	return g.run(), cleanups
}

func TestGuard(t *testing.T) {
	for _, c := range []struct {
		name, script   string
		sig            syscall.Signal
		failures       int
		code, cleanups int
	}{
		{"clean end", "exit 0", 0, 0, 0, 0},
		{"error exit", "exit 2", 0, 0, 1, 1},
		{"killed", "kill -9 $$", 0, 0, 1, 1},
		{"cleanup is retried", "kill -9 $$", 0, 2, 1, 3},
		{"cleanup gives up", "kill -9 $$", 0, 9, 1, 3},
		{"stop is forwarded", "trap \"exit 0\" TERM; while :; do sleep .05; done", syscall.SIGTERM, 0, 0, 0},
		{"stop without a clean end", "while :; do sleep .05; done", syscall.SIGTERM, 0, 1, 1},
	} {
		code, n := runGuard(t, c.script, c.sig, c.failures)
		if code != c.code || n != c.cleanups {
			t.Errorf("%s: code %d, cleanups %d; want %d, %d", c.name, code, n, c.code, c.cleanups)
		}
	}
}

// TestGuardHelper is the guard process for TestGuardKilled, not a test of its own.
func TestGuardHelper(t *testing.T) {
	dir := os.Getenv("GUARD_HELPER_DIR")
	if dir == "" {
		t.Skip("helper")
	}
	g := &guard{cleanup: func() error { return nil }, stop: make(chan os.Signal),
		cmd: exec.Command("sh", "-c", "trap \"echo ok >"+dir+"/clean; exit 0\" TERM; echo $$ >"+dir+"/pid; while :; do sleep .05; done")}
	os.Exit(g.run())
}

func TestGuardKilled(t *testing.T) {
	dir := t.TempDir()
	h := exec.Command(os.Args[0], "-test.run=^TestGuardHelper$")
	h.Env = append(os.Environ(), "GUARD_HELPER_DIR="+dir)
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	wait := func(f string) string {
		for i := 0; i < 100; i++ {
			if b, err := os.ReadFile(dir + "/" + f); err == nil && len(b) > 0 {
				return strings.TrimSpace(string(b))
			}
			time.Sleep(50 * time.Millisecond)
		}
		return ""
	}
	pid, _ := strconv.Atoi(wait("pid"))
	if pid == 0 {
		t.Fatal("child did not start")
	}
	_ = h.Process.Kill()
	_ = h.Wait()
	if wait("clean") != "ok" {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("the child was not asked to stop when the guard was killed")
	}
}
