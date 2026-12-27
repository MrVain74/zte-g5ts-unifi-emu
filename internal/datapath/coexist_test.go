package datapath

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fakeSys is a small model of ip/iptables, enough for the coexistence datapath.
type fakeSys struct {
	chains map[string][]string // "table chain" -> rules
	rules  []string            // "500: from ..."
	routes []string            // table 300
	link   string
	addr   string
	cell   string
	fwd    string
	failOn string
	log    []string
}

func newFake() *fakeSys {
	return &fakeSys{fwd: "1", cell: "10.20.30.40/30", chains: map[string][]string{
		"filter INPUT": {"-j zone_input"}, "filter FORWARD": {"-j zone_forward"}, "nat POSTROUTING": {"-j zone_post"}, "mangle FORWARD": {},
	}, rules: []string{"0: from all lookup local", "1001: from all iif x lookup 1", "32766: from all lookup main"}}
}

var errNo = errors.New("no")

func (f *fakeSys) Read(tool string, a ...string) (string, error) {
	s := tool + " " + strings.Join(a, " ")
	switch {
	case s == "sysctl -n net.ipv4.ip_forward":
		return f.fwd + "\n", nil
	case s == "ip -4 rule show":
		return strings.Join(f.rules, "\n"), nil
	case s == "ip -4 route show table 300":
		return strings.Join(f.routes, "\n"), nil
	case s == "ip -d link show dev ugre1":
		if f.link == "" {
			return "", errNo
		}
		return f.link, nil
	case s == "ip -4 -o addr show dev ugre1":
		if f.addr == "" {
			return "", nil
		}
		return "9: ugre1 inet " + f.addr + " scope global ugre1", nil
	case strings.HasPrefix(s, "ip -4 -o addr show dev "):
		return "3: rmnet inet " + f.cell + " scope global", nil
	case tool == "iptables" && a[4] == "-S":
		c, ok := f.chains[a[3]+" "+a[5]]
		if !ok {
			return "", errNo
		}
		out := "-N " + a[5] + "\n"
		for _, r := range c {
			out += "-A " + a[5] + " " + r + "\n"
		}
		return out, nil
	case tool == "iptables" && a[4] == "-C":
		if slices.Contains(f.chains[a[3]+" "+a[5]], strings.Join(a[6:], " ")) {
			return "", nil
		}
		return "", errNo
	}
	return "", fmt.Errorf("unexpected read %q", s)
}

func (f *fakeSys) Write(tool string, a ...string) error {
	s := tool + " " + strings.Join(a, " ")
	f.log = append(f.log, s)
	if f.failOn != "" && strings.Contains(s, f.failOn) {
		return errNo
	}
	switch {
	case tool == "sysctl":
	case strings.HasPrefix(s, "ip -4 rule add pref "):
		f.rules = append(f.rules, a[4]+": "+strings.Join(a[5:], " "))
	case strings.HasPrefix(s, "ip -4 rule del pref "):
		i := slices.IndexFunc(f.rules, func(r string) bool { return strings.HasPrefix(r, a[4]+":") })
		if i < 0 {
			return errNo
		}
		f.rules = slices.Delete(f.rules, i, i+1)
	case strings.HasPrefix(s, "ip -4 route add table 300 "):
		f.routes = append(f.routes, strings.Join(a[5:], " "))
	case s == "ip -4 route flush table 300 proto 213":
		f.routes = nil
	case s == "ip link del ugre1":
		f.link, f.addr, f.routes = "", "", slices.DeleteFunc(f.routes, func(r string) bool { return strings.Contains(r, "ugre1") })
	case strings.HasPrefix(s, "ip tunnel add ugre1"):
		f.link = "9: ugre1@NONE: <POINTOPOINT,NOARP> mtu 1400 qdisc noop\n link/gre 1 peer 2 promiscuity 0\n gre remote " + a[6] + " local " + a[8] + " ttl 255"
	case strings.HasPrefix(s, "ip addr add "):
		f.addr = a[2]
	case strings.HasPrefix(s, "ip link set ugre1 mtu"):
		f.link = strings.Replace(strings.Replace(f.link, "NOARP>", "NOARP,UP,LOWER_UP>", 1), "mtu 1400", "mtu "+a[4], 1)
	case tool == "iptables":
		k := a[3] + " " + a[5]
		switch a[4] {
		case "-N":
			f.chains[k] = nil
		case "-F":
			f.chains[k] = nil
		case "-X":
			delete(f.chains, k)
		case "-A":
			f.chains[k] = append(f.chains[k], strings.Join(a[6:], " "))
		case "-I":
			f.chains[k] = append([]string{strings.Join(a[7:], " ")}, f.chains[k]...)
		case "-D":
			i := slices.Index(f.chains[k], strings.Join(a[6:], " "))
			if i < 0 {
				return errNo
			}
			f.chains[k] = slices.Delete(f.chains[k], i, i+1)
		}
	default:
		return fmt.Errorf("unexpected write %q", s)
	}
	return nil
}

func (f *fakeSys) dump() string {
	return fmt.Sprint(f.chains, f.rules, f.routes, f.link, f.addr)
}

func good() Coex {
	return Coex{LocalIP: "192.168.1.50", RemoteIP: "192.168.1.1", TunnelIP: "100.127.125.128", TunnelMask: "255.255.255.254",
		WWAN: "rmnet_data0", CellIP: "10.20.30.40", CellGW: "10.20.30.41", WWANMTU: 1428}
}

func TestCoexEnsureIsIdempotentAndTeardownLeavesNothing(t *testing.T) {
	f := newFake()
	before := f.dump()
	if n, err := good().Ensure(f); err != nil || n == 0 {
		t.Fatalf("first: n=%d err=%v", n, err)
	}
	if n, err := good().Ensure(f); err != nil || n != 0 {
		t.Fatalf("second: n=%d err=%v log=%v", n, err, f.log)
	}
	if f.chains["filter FORWARD"][0] != "-j G5TS_FWD" || f.chains["filter FORWARD"][1] != "-j zone_forward" {
		t.Fatalf("jump not in front: %v", f.chains["filter FORWARD"])
	}
	if _, err := CoexTeardown(f); err != nil {
		t.Fatal(err)
	}
	if f.dump() != before {
		t.Fatalf("residue:\n%s\n%s", before, f.dump())
	}
	if n, err := CoexTeardown(f); err != nil || n != 0 {
		t.Fatalf("teardown of a clean system: n=%d err=%v", n, err)
	}
}

func TestCoexNeverTouchesForeignState(t *testing.T) {
	f := newFake()
	if _, err := good().Ensure(f); err != nil {
		t.Fatal(err)
	}
	if _, err := CoexTeardown(f); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.log {
		for _, bad := range []string{" -P ", "flush dev rmnet", "table main", "gre1 ", "ip_forward", "dev rmnet_data0 mtu"} {
			if strings.Contains(strings.ReplaceAll(l, "ugre1", "OWN")+" ", bad) {
				t.Errorf("forbidden command: %s", l)
			}
		}
	}
}

func TestCoexRefusesForeignResources(t *testing.T) {
	for name, mod := range map[string]func(*fakeSys){
		"rule":  func(f *fakeSys) { f.rules = append(f.rules, "510: from all lookup 7") },
		"table": func(f *fakeSys) { f.routes = []string{"default via 1.2.3.4 dev eth0"} },
		"link":  func(f *fakeSys) { f.link = "9: ugre1: <UP> mtu 1500\n link/ether 00:11" },
	} {
		f := newFake()
		mod(f)
		before := f.dump()
		m := Manager{X: f}
		c := good()
		if err := m.Sync(&c, ""); !errors.Is(err, ErrForeign) {
			t.Errorf("%s: err=%v", name, err)
		}
		if f.dump() != before {
			t.Errorf("%s: foreign state changed", name)
		}
	}
}

func TestCoexPreflight(t *testing.T) {
	f := newFake()
	f.fwd = "0"
	if _, err := good().Ensure(f); err == nil || len(f.log) > 0 {
		t.Error("ip_forward=0 accepted")
	}
	f = newFake()
	f.cell = "10.9.9.9/30"
	if _, err := good().Ensure(f); err == nil || len(f.log) > 0 {
		t.Error("wrong cell address accepted")
	}
	for name, mod := range map[string]func(*Coex){
		"odd /31 peer":  func(c *Coex) { c.TunnelIP = "100.127.125.129" },
		"overlap":       func(c *Coex) { c.TunnelIP, c.TunnelMask = "192.168.1.60", "255.255.255.0" },
		"bad ip":        func(c *Coex) { c.CellIP = "0" },
		"option as dev": func(c *Coex) { c.WWAN = "-x" },
		"whole net":     func(c *Coex) { c.TunnelMask = "0.0.0.0" },
	} {
		c := good()
		mod(&c)
		if _, err := c.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestManagerRollbackGraceRepairAndChange(t *testing.T) {
	f := newFake()
	before := f.dump()
	c := good()
	m := Manager{X: f}
	for _, step := range []string{"-N G5TS_MSS", "rule add pref 520", "tunnel add", "route add table 300 unreachable"} {
		f.failOn = step
		if err := m.Sync(&c, ""); err == nil {
			t.Fatalf("%s: no error", step)
		}
		if f.dump() != before || m.Active() {
			t.Fatalf("%s: rollback incomplete:\n%s", step, f.dump())
		}
	}
	f.failOn = ""
	if err := m.Sync(&c, ""); err != nil || !m.Active() {
		t.Fatal(err)
	}
	// firewall reload drops the jump -> repaired
	f.chains["filter FORWARD"] = []string{"-j zone_forward"}
	if err := m.Sync(&c, ""); err != nil || f.chains["filter FORWARD"][0] != "-j G5TS_FWD" {
		t.Fatalf("not repaired: %v %v", err, f.chains["filter FORWARD"])
	}
	// new cellular address
	f.cell = "10.20.30.50/30"
	c2 := c
	c2.CellIP = "10.20.30.50"
	if err := m.Sync(&c2, ""); err != nil || !strings.Contains(f.chains["nat G5TS_POST"][0], "10.20.30.50") {
		t.Fatalf("not updated: %v %v", err, f.chains["nat G5TS_POST"])
	}
	// short outage is tolerated, a longer one removes everything
	_ = m.Sync(nil, "x")
	_ = m.Sync(nil, "x")
	if !m.Active() {
		t.Fatal("removed too early")
	}
	_ = m.Sync(nil, "x")
	if m.Active() || f.dump() != before {
		t.Fatal("not removed")
	}
}

func TestManagerDryRunChangesNothing(t *testing.T) {
	f := newFake()
	c := good()
	var out string
	m := Manager{X: f, Dry: true, Logf: func(s string, a ...any) { out += fmt.Sprintf(s, a...) }}
	if err := m.Sync(&c, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.log) != 0 || !strings.Contains(out, "ip tunnel add ugre1") {
		t.Fatalf("writes=%v out=%s", f.log, out)
	}
}

func TestSystemExecWhitelist(t *testing.T) {
	if _, err := (SystemExec{}).Read("sh", "-c", "true"); err == nil {
		t.Fatal("sh allowed")
	}
}
