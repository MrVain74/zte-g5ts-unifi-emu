package datapath

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Exec runs the network tools. Reads never change anything; writes do. The split lets the
// dry run inspect the real state while changing nothing.
type Exec interface {
	Read(tool string, args ...string) (string, error)
	Write(tool string, args ...string) error
}

var allowedTools = map[string]bool{"ip": true, "iptables": true, "sysctl": true}

// SystemExec executes the tools for real (no shell, whitelist, timeout).
type SystemExec struct {
	Timeout time.Duration // 0 -> 10 s
	Logf    func(string, ...any)
}

func (s SystemExec) run(tool string, args []string) (string, error) {
	if !allowedTools[tool] {
		return "", fmt.Errorf("datapath: tool %q not allowed", tool)
	}
	t := s.Timeout
	if t == 0 {
		t = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), t)
	defer cancel()
	c := exec.CommandContext(ctx, tool, args...)
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	var out, errOut strings.Builder
	c.Stdout, c.Stderr = &out, &errOut
	if err := c.Run(); err != nil {
		return out.String(), fmt.Errorf("%s %s: %w: %s", tool, strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

func (s SystemExec) Read(tool string, args ...string) (string, error) { return s.run(tool, args) }

func (s SystemExec) Write(tool string, args ...string) error {
	if s.Logf != nil {
		s.Logf("datapath: %s %s", tool, strings.Join(args, " "))
	}
	_, err := s.run(tool, args)
	return err
}

// DryRun forwards reads to R and records writes instead of executing them.
type DryRun struct {
	R    Exec
	Cmds []string
}

func (d *DryRun) Read(tool string, args ...string) (string, error) { return d.R.Read(tool, args...) }

func (d *DryRun) Write(tool string, args ...string) error {
	d.Cmds = append(d.Cmds, tool+" "+strings.Join(args, " "))
	return nil
}
