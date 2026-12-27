package datapath

import (
	"fmt"
	"strings"
)

// downGrace is how many consecutive syncs without an uplink are tolerated before the
// datapath is removed (a single failed status read must not interrupt the tunnel).
const downGrace = 3

// Manager keeps the coexistence datapath in the wanted state. Sync is called periodically,
// because a firewall reload of the ZTE firmware may drop the jumps into our chains.
type Manager struct {
	X    Exec
	Dry  bool // record and log the commands, change nothing
	Logf func(string, ...any)

	clean   bool // the system is known to hold nothing of ours
	cur     *Coex
	missing int
	lastMsg string
}

func (m *Manager) log(f string, a ...any) {
	s := fmt.Sprintf(f, a...)
	if m.Logf != nil && s != m.lastMsg { // do not repeat the same message on every tick
		m.Logf("%s", s)
	}
	m.lastMsg = s
}

// Active reports whether the datapath is currently set up.
func (m *Manager) Active() bool { return m.cur != nil }

// Down removes the datapath now.
func (m *Manager) Down(reason string) error {
	m.missing = 0
	if m.clean {
		return nil
	}
	if m.Dry {
		d := &DryRun{R: m.X}
		_, _ = CoexTeardown(d)
		m.cur = nil
		m.log("datapath dry-run: down (%s)%s", reason, list(d.Cmds))
		return nil
	}
	n, err := CoexTeardown(m.X)
	m.cur = nil
	if err != nil {
		m.log("datapath: teardown (%s) incomplete, will retry: %v", reason, err)
		return err
	}
	m.clean = true
	if n > 0 {
		m.log("datapath: removed (%s)", reason)
	}
	return nil
}

func list(cmds []string) string {
	if len(cmds) == 0 {
		return ": nothing to do"
	}
	return ":\n  " + strings.Join(cmds, "\n  ")
}

// Sync applies want. nil means that there is currently no usable uplink or tunnel config.
func (m *Manager) Sync(want *Coex, reason string) error {
	if want == nil {
		m.missing++
		if m.cur != nil && m.missing < downGrace {
			return nil
		}
		return m.Down(reason)
	}
	m.missing = 0
	if m.Dry {
		d := &DryRun{R: m.X}
		_, err := want.Ensure(d)
		if err != nil {
			m.log("datapath dry-run: %v", err)
			return err
		}
		m.log("datapath dry-run%s", list(d.Cmds))
		return nil
	}
	if m.cur != nil && *m.cur != *want {
		if err := m.Down("parameters changed"); err != nil {
			return err
		}
	}
	m.clean = false
	n, err := want.Ensure(m.X)
	if err == nil && n > 0 { // the second pass must find nothing left to do
		var again int
		if again, err = want.Ensure(m.X); err == nil && again > 0 {
			err = fmt.Errorf("datapath: state does not settle (%d changes in the second pass)", again)
		}
	}
	if err != nil {
		m.log("datapath: setup failed, rolling back: %v", err)
		_ = m.Down("rollback")
		return err
	}
	if m.cur == nil {
		m.log("datapath: up, tunnel %s -> %s, uplink %s", want.LocalIP, want.RemoteIP, want.WWAN)
	} else if n > 0 {
		m.log("datapath: repaired (%d changes)", n)
		m.lastMsg = ""
	}
	c := *want
	m.cur = &c
	return nil
}
