package datapath

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Coexistence datapath: the failover GRE datapath in a form that can run NEXT TO the ZTE
// network stack (fw3, mwan3, zte_cutoff_protect). In contrast to Plan, which reproduces the
// U5G-Max rule set for a device that owns its whole network configuration, this one
//
//   - uses its own interface name (ZTE's gre_client.sh owns gre1), table and rule priorities,
//   - keeps its iptables rules in own chains, reached by one jump per built-in chain,
//   - never changes a chain policy, the main routing table, or the cellular interface,
//   - tags its rules and routes with a routing protocol number, so that a teardown (also
//     after a crash) finds exactly what belongs to it.
const (
	CoexGREIface = "ugre1"
	CoexTable    = "300"
	CoexProto    = "213" // ownership tag on ip rules and routes; a number without a name in rt_protos

	// Priorities before mwan3 (1000-3254) and the ZTE rules (10000+).
	prefOuter = "500" // GRE outer packets and informs to the UX7: main table, no mwan3 marks
	prefIn    = "510" // from the tunnel: to the cellular uplink
	prefBack  = "520" // to the tunnel subnet: back into the tunnel
)

// ErrForeign means that a resource we need is already used by something else.
var ErrForeign = errors.New("datapath: resource in use by another component")

// Coex are the inputs of the coexistence datapath. It is comparable.
type Coex struct {
	LocalIP    string // own address towards the UX7 (GRE local)
	RemoteIP   string // UX7 address (GRE remote)
	TunnelIP   string // system_cfg mbb.gre.tunnel.ip
	TunnelMask string // system_cfg mbb.gre.tunnel.netmask
	WWAN       string // cellular interface as reported by the ZTE firmware
	CellIP     string // its address
	CellGW     string // its gateway, "" = point-to-point
	WWANMTU    int    // 0 = unknown
}

func (c Coex) params() Params {
	return Params{LocalLANIP: c.LocalIP, GatewayIP: c.RemoteIP, TunnelIP: c.TunnelIP, TunnelMask: c.TunnelMask,
		WWANIface: c.WWAN, CellIP: c.CellIP, WWANMTU: c.WWANMTU, GREIface: CoexGREIface}
}

// Validate checks the values themselves, without looking at the system.
func (c Coex) Validate() (Derived, error) {
	for n, v := range map[string]string{"LocalIP": c.LocalIP, "RemoteIP": c.RemoteIP, "TunnelIP": c.TunnelIP, "CellIP": c.CellIP} {
		if !isIPv4(v) {
			return Derived{}, fmt.Errorf("datapath: %s is not an IPv4 address: %q", n, v)
		}
	}
	if c.CellGW != "" && !isIPv4(c.CellGW) {
		return Derived{}, fmt.Errorf("datapath: CellGW is not an IPv4 address: %q", c.CellGW)
	}
	if c.WWAN == "" || c.WWAN == CoexGREIface || strings.HasPrefix(c.WWAN, "-") {
		return Derived{}, fmt.Errorf("datapath: bad cellular interface %q", c.WWAN)
	}
	d, err := c.params().Derive()
	if err != nil {
		return d, err
	}
	if d.Prefix < 8 {
		return d, fmt.Errorf("datapath: tunnel subnet %s is too large", d.Subnet)
	}
	_, sub, err := net.ParseCIDR(d.Subnet)
	if err != nil {
		return d, err
	}
	if !sub.Contains(net.ParseIP(d.PeerIP)) {
		return d, fmt.Errorf("datapath: tunnel peer %s is outside of %s", d.PeerIP, d.Subnet)
	}
	for _, ip := range []string{c.LocalIP, c.RemoteIP, c.CellIP} {
		if sub.Contains(net.ParseIP(ip)) {
			return d, fmt.Errorf("datapath: tunnel subnet %s overlaps with %s", d.Subnet, ip)
		}
	}
	return d, nil
}

// chain is one own iptables chain with its contents and the built-in chain that jumps to it.
type chain struct {
	table, name, parent string
	rules               [][]string
}

func (c Coex) chains(d Derived) []chain {
	g, w, mss := CoexGREIface, c.WWAN, strconv.Itoa(d.IPv4MSS)
	f := strings.Fields
	return []chain{
		{"filter", "G5TS_IN", "INPUT", [][]string{
			f("-s " + c.RemoteIP + "/32 -d " + c.LocalIP + "/32 -p gre -j ACCEPT"),
			f("-i " + g + " -d " + c.TunnelIP + "/32 -p icmp -j ACCEPT"),
			f("-i " + g + " -j DROP"), // no access to the ZTE services through the tunnel
		}},
		{"filter", "G5TS_FWD", "FORWARD", [][]string{
			f("-i " + g + " -o " + w + " -s " + d.Subnet + " -j ACCEPT"),
			f("-i " + w + " -o " + g + " -d " + d.PeerIP + "/32 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT"),
			f("-i " + g + " -j DROP"),
			f("-o " + g + " -j DROP"),
		}},
		{"nat", "G5TS_POST", "POSTROUTING", [][]string{
			f("-s " + d.Subnet + " -o " + w + " -j SNAT --to-source " + c.CellIP),
		}},
		{"mangle", "G5TS_MSS", "FORWARD", [][]string{
			f("-i " + w + " -o " + g + " -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --set-mss " + mss),
			f("-i " + g + " -o " + w + " -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --set-mss " + mss),
		}},
	}
}

func ipt(table string, args ...string) []string {
	return append([]string{"-w", "5", "-t", table}, args...)
}

// ---------------------------------------------------------------- reading the state

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.Join(strings.Fields(strings.ReplaceAll(l, "[detached]", "")), " ")
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func hasTag(line string) bool { return strings.Contains(" "+line+" ", " proto "+CoexProto+" ") }

// rulesAt returns the ip rules (without the priority) at one of our priorities.
func rulesAt(e Exec, pref string) ([]string, error) {
	out, err := e.Read("ip", "-4", "rule", "show")
	if err != nil {
		return nil, err
	}
	var r []string
	for _, l := range lines(out) {
		if p, rest, ok := strings.Cut(l, ":"); ok && p == pref {
			r = append(r, strings.TrimSpace(rest))
		}
	}
	return r, nil
}

// tableRoutes lists our routing table; a table that does not exist yet is empty.
func tableRoutes(e Exec) []string {
	out, err := e.Read("ip", "-4", "route", "show", "table", CoexTable)
	if err != nil {
		return nil
	}
	return lines(out)
}

func field(line, key string) string {
	f := strings.Fields(line)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == key {
			return f[i+1]
		}
	}
	return ""
}

// link describes our tunnel interface as it exists now.
type link struct {
	exists, gre, up bool
	mtu             string
	local, remote   string
}

func readLink(e Exec) link {
	out, err := e.Read("ip", "-d", "link", "show", "dev", CoexGREIface)
	if err != nil || strings.TrimSpace(out) == "" {
		return link{}
	}
	l := link{exists: true}
	s := strings.Join(lines(out), " ")
	l.gre = strings.Contains(s, "link/gre ") && strings.Contains(s, " gre remote ")
	l.local, l.remote, l.mtu = field(s, "local"), field(s, "remote"), field(s, "mtu")
	if a, b, ok := strings.Cut(s, "<"); ok && a != "" {
		flags, _, _ := strings.Cut(b, ">")
		l.up = strings.Contains(","+flags+",", ",UP,")
	}
	return l
}

// addrs returns the IPv4 addresses with prefix of an interface.
func addrs(e Exec, dev string) ([]string, error) {
	out, err := e.Read("ip", "-4", "-o", "addr", "show", "dev", dev)
	if err != nil {
		return nil, err
	}
	var r []string
	for _, l := range lines(out) {
		if a := field(l, "inet"); a != "" {
			r = append(r, a)
		}
	}
	return r, nil
}

// ---------------------------------------------------------------- preflight

// Preflight refuses to start when the system does not match the inputs or when a resource
// belongs to somebody else. It only reads.
func (c Coex) Preflight(e Exec) error {
	if _, err := c.Validate(); err != nil {
		return err
	}
	if v, err := e.Read("sysctl", "-n", "net.ipv4.ip_forward"); err != nil || strings.TrimSpace(v) != "1" {
		return fmt.Errorf("datapath: net.ipv4.ip_forward is not 1 (the ZTE firmware sets it); not changing a global setting")
	}
	cell, err := addrs(e, c.WWAN)
	if err != nil {
		return fmt.Errorf("datapath: cellular interface: %w", err)
	}
	found := false
	for _, a := range cell {
		ip, _, _ := strings.Cut(a, "/")
		found = found || ip == c.CellIP
		if ip == c.LocalIP {
			return fmt.Errorf("datapath: the UX7 would be reached through the cellular interface %s", c.WWAN)
		}
	}
	if !found {
		return fmt.Errorf("datapath: %s does not hold %s", c.WWAN, c.CellIP)
	}
	if l := readLink(e); l.exists && !l.gre {
		return fmt.Errorf("%w: interface %s", ErrForeign, CoexGREIface)
	}
	for _, r := range tableRoutes(e) {
		if !hasTag(r) {
			return fmt.Errorf("%w: table %s: %s", ErrForeign, CoexTable, r)
		}
	}
	for _, p := range []string{prefOuter, prefIn, prefBack} {
		rs, err := rulesAt(e, p)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if !hasTag(r) {
				return fmt.Errorf("%w: ip rule %s: %s", ErrForeign, p, r)
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------- ensure

// counter counts writes, so that Ensure can say whether anything had to change.
type counter struct {
	Exec
	n int
}

func (c *counter) Write(tool string, args ...string) error {
	c.n++
	return c.Exec.Write(tool, args...)
}

// Ensure brings the system into the wanted state and returns the number of changes. It is
// idempotent: with everything in place it only reads.
func (c Coex) Ensure(x Exec) (int, error) {
	e := &counter{Exec: x}
	if err := c.Preflight(e); err != nil {
		return 0, err
	}
	d, err := c.Validate()
	if err != nil {
		return 0, err
	}
	// Firewall first: from the first packet on the tunnel is confined to the uplink.
	for _, ch := range c.chains(d) {
		if err := ch.ensure(e); err != nil {
			return e.n, err
		}
	}
	for _, r := range []struct {
		pref string
		sel  string
	}{
		{prefOuter, "from " + c.LocalIP + " to " + c.RemoteIP + " lookup main"},
		{prefIn, "from all iif " + CoexGREIface + " lookup " + CoexTable},
		{prefBack, "from all to " + d.Subnet + " lookup " + CoexTable},
	} {
		if err := ensureRule(e, r.pref, r.sel); err != nil {
			return e.n, err
		}
	}
	if err := c.ensureLink(e, d); err != nil {
		return e.n, err
	}
	if err := c.ensureRoutes(e, d); err != nil {
		return e.n, err
	}
	return e.n, nil
}

func (ch chain) ensure(e Exec) error {
	have, err := e.Read("iptables", ipt(ch.table, "-S", ch.name)...)
	exists := err == nil
	if !exists {
		if err := e.Write("iptables", ipt(ch.table, "-N", ch.name)...); err != nil {
			return err
		}
	}
	ok := exists && strings.Count("\n"+have, "\n-A ") == len(ch.rules)
	for _, r := range ch.rules {
		if !ok {
			break
		}
		_, err := e.Read("iptables", ipt(ch.table, append([]string{"-C", ch.name}, r...)...)...)
		ok = err == nil
	}
	if !ok {
		if exists {
			if err := e.Write("iptables", ipt(ch.table, "-F", ch.name)...); err != nil {
				return err
			}
		}
		for _, r := range ch.rules {
			if err := e.Write("iptables", ipt(ch.table, append([]string{"-A", ch.name}, r...)...)...); err != nil {
				return err
			}
		}
	}
	if _, err := e.Read("iptables", ipt(ch.table, "-C", ch.parent, "-j", ch.name)...); err != nil {
		return e.Write("iptables", ipt(ch.table, "-I", ch.parent, "1", "-j", ch.name)...)
	}
	return nil
}

func ensureRule(e Exec, pref, sel string) error {
	have, err := rulesAt(e, pref)
	if err != nil {
		return err
	}
	want := sel + " proto " + CoexProto
	if len(have) == 1 && have[0] == want {
		return nil
	}
	for range have { // preflight made sure that all of them are ours
		if err := e.Write("ip", "-4", "rule", "del", "pref", pref); err != nil {
			return err
		}
	}
	args := append([]string{"-4", "rule", "add", "pref", pref}, strings.Fields(want)...)
	return e.Write("ip", args...)
}

func (c Coex) ensureLink(e Exec, d Derived) error {
	l := readLink(e)
	if l.exists && (l.local != c.LocalIP || l.remote != c.RemoteIP) {
		if err := e.Write("ip", "link", "del", CoexGREIface); err != nil {
			return err
		}
		l = link{}
	}
	if !l.exists {
		if err := e.Write("ip", "tunnel", "add", CoexGREIface, "mode", "gre",
			"remote", c.RemoteIP, "local", c.LocalIP, "ttl", "255"); err != nil {
			return err
		}
		// Only IPv4 is carried; best effort, the kernel may have no IPv6.
		_ = e.Write("sysctl", "-qw", "net.ipv6.conf."+CoexGREIface+".disable_ipv6=1")
	}
	want := fmt.Sprintf("%s/%d", c.TunnelIP, d.Prefix)
	have, _ := addrs(e, CoexGREIface)
	if len(have) != 1 || have[0] != want {
		if len(have) > 0 {
			if err := e.Write("ip", "-4", "addr", "flush", "dev", CoexGREIface); err != nil {
				return err
			}
		}
		// noprefixroute: the main table stays untouched.
		if err := e.Write("ip", "addr", "add", want, "dev", CoexGREIface, "noprefixroute"); err != nil {
			return err
		}
	}
	if mtu := strconv.Itoa(GREMTU); !l.up || l.mtu != mtu {
		return e.Write("ip", "link", "set", CoexGREIface, "mtu", mtu, "up")
	}
	return nil
}

func (c Coex) ensureRoutes(e Exec, d Derived) error {
	def := "default dev " + c.WWAN + " proto " + CoexProto
	if c.CellGW != "" && c.CellGW != c.CellIP {
		def = "default via " + c.CellGW + " dev " + c.WWAN + " proto " + CoexProto + " onlink"
	}
	want := []string{
		def,
		d.Subnet + " dev " + CoexGREIface + " proto " + CoexProto,
		// Without the uplink, tunnel traffic must not fall through to the main table, whose
		// default route may point back to the UX7.
		"unreachable default proto " + CoexProto + " metric 4000000000",
	}
	var have []string
	for _, r := range tableRoutes(e) {
		// "scope link" and "dev lo" are added by the display only
		r = strings.ReplaceAll(strings.ReplaceAll(r, " scope link", ""), " dev lo", "")
		have = append(have, r)
	}
	same := len(have) == len(want)
	for _, w := range want {
		found := false
		for _, h := range have {
			found = found || h == w
		}
		same = same && found
	}
	if same {
		return nil
	}
	if len(have) > 0 {
		if err := e.Write("ip", "-4", "route", "flush", "table", CoexTable, "proto", CoexProto); err != nil {
			return err
		}
	}
	for _, w := range want {
		if err := e.Write("ip", append([]string{"-4", "route", "add", "table", CoexTable}, strings.Fields(w)...)...); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- teardown

// CoexTeardown removes everything Ensure creates and nothing else. It needs no parameters,
// so it also cleans up after a crash, and it is a no-op on a clean system.
func CoexTeardown(x Exec) (int, error) {
	e := &counter{Exec: x}
	var errs []error
	do := func(tool string, args ...string) bool {
		err := e.Write(tool, args...)
		if err != nil {
			errs = append(errs, err)
		}
		return err == nil
	}
	// The tunnel first: no more traffic, then the rules can go.
	if l := readLink(e); l.exists && l.gre {
		do("ip", "link", "del", CoexGREIface)
	}
	for _, p := range []string{prefOuter, prefIn, prefBack} {
		rs, err := rulesAt(e, p)
		if err != nil {
			errs = append(errs, err)
		}
		for _, r := range rs {
			if hasTag(r) {
				do("ip", append([]string{"-4", "rule", "del", "pref", p}, strings.Fields(r)...)...)
			}
		}
	}
	for _, r := range tableRoutes(e) {
		if hasTag(r) {
			do("ip", "-4", "route", "flush", "table", CoexTable, "proto", CoexProto)
			break
		}
	}
	for _, ch := range (Coex{}).chains(Derived{}) {
		out, err := e.Read("iptables", ipt(ch.table, "-S", ch.parent)...)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, l := range lines(out) {
			if l == "-A "+ch.parent+" -j "+ch.name {
				do("iptables", ipt(ch.table, "-D", ch.parent, "-j", ch.name)...)
			}
		}
		if _, err := e.Read("iptables", ipt(ch.table, "-S", ch.name)...); err == nil {
			if do("iptables", ipt(ch.table, "-F", ch.name)...) {
				do("iptables", ipt(ch.table, "-X", ch.name)...)
			}
		}
	}
	return e.n, errors.Join(errs...)
}
