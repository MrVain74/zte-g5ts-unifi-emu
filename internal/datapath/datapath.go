// Package datapath builds — but never executes — the network datapath for the failover
// operating mode: G5TS as a mobile backup-WAN uplink of the UniFi UX7.
//
// It is a logic-only port of the proven GRE datapath. Two references were reconciled:
//
//   - The ORIGINAL U5G-Max firmware, etc/mbbcfg/activate_mbb_network_inet_interface.sh,
//     failover branch. This is the authoritative, nachgewiesene behaviour and it NATs the
//     tunnelled traffic onto the cellular wwan0 with iptables + routing table 3 — exactly
//     our case. The emitted commands here reproduce THAT rule set.
//   - unifi-hotspot-gateway/uhg/datapath.py. Same structure (idempotent GRE build, peer =
//     tunnel IP + 1, GRE MTU 1476, MSS clamp, policy routing, teardown) but it targets a
//     Wi-Fi hotspot (wlan0) with nftables. Divergences are documented in README.md.
//
// Phase B contract: this package ONLY takes parameters, validates them, and produces the
// ordered list of commands as data. It runs no ip/iptables/ip6tables/sysctl/nft itself.
package datapath

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Mode is the operating mode (data plane), orthogonal to the inform mode (control plane).
type Mode string

const (
	ModeFailover        Mode = "failover"         // implemented in Phase B
	ModePrimaryInternet Mode = "primary_internet" // architecturally reserved; not yet built
)

// Constants taken from the firmware and uhg reference.
const (
	GREMTU            = 1476 // UniFi fixes the GRE end at 1500 - 20 (IPv4) - 4 (GRE)
	MinMTU            = 1280 // IPv6 minimum link MTU
	MaxMTU            = 1500
	DefaultGREIface   = "gre1"
	DefaultWWANIface  = "wwan0"
	DefaultRouteTable = 3 // firmware uses table 3 in failover mode
)

// Params holds every input the failover datapath needs. Sources, per field, are noted;
// none are hard-coded — tunnel values come from the controller's system_cfg, cellular
// values from the ZTE firmware/ubus, LAN values from the local interface facing the UX7.
type Params struct {
	// --- GRE over the LAN cable to the UX7 ---
	LANIface   string // local interface facing the UX7 (e.g. eth0 or br0)
	LocalLANIP string // our LAN IPv4 = GRE local endpoint (firmware: get_lan_ip)
	GatewayIP  string // UX7 LAN IPv4 = GRE remote endpoint (firmware: get_gw_ip, default gw on br0)
	GREIface   string // "gre1"
	TunnelIP   string // inner tunnel IP, from system_cfg mbb.gre.tunnel.ip
	TunnelMask string // from system_cfg mbb.gre.tunnel.netmask (dotted, e.g. 255.255.255.254)

	// --- Cellular uplink (held by the ZTE firmware; read via ubus) ---
	WWANIface    string // "wwan0"
	CellIP       string // ipv4-address of the cellular link
	CellMask     string // ipv4-netmask
	PrimaryDNS   string // ipv4-primary-dns (optional)
	SecondaryDNS string // ipv4-secondary-dns (optional)
	WWANMTU      int    // modem MTU; 0 -> default 1500, clamped to [MinMTU, MaxMTU]

	// --- routing ---
	RouteTable int // 0 -> DefaultRouteTable (3)
}

// withDefaults returns a copy with iface names, route table and MTU filled in.
func (p Params) withDefaults() Params {
	if p.GREIface == "" {
		p.GREIface = DefaultGREIface
	}
	if p.WWANIface == "" {
		p.WWANIface = DefaultWWANIface
	}
	if p.RouteTable == 0 {
		p.RouteTable = DefaultRouteTable
	}
	if p.WWANMTU == 0 {
		p.WWANMTU = MaxMTU
	}
	if p.WWANMTU < MinMTU {
		p.WWANMTU = MinMTU
	}
	if p.WWANMTU > MaxMTU {
		p.WWANMTU = MaxMTU
	}
	return p
}

// Command is one line of the datapath plan: a tool and its arguments, with an explanatory
// comment. It is pure data; nothing here executes it.
type Command struct {
	Tool    string // "ip", "iptables", "ip6tables", "sysctl", or "#" for a section header
	Args    []string
	Comment string
}

func (c Command) String() string {
	if c.Tool == "#" {
		return "# " + strings.Join(c.Args, " ")
	}
	return c.Tool + " " + strings.Join(c.Args, " ")
}

func header(text string) Command              { return Command{Tool: "#", Args: []string{text}} }
func cmd(tool string, args ...string) Command { return Command{Tool: tool, Args: args} }

// ---------------------------------------------------------------- address helpers

func maskToPrefix(mask string) (int, error) {
	ip := net.ParseIP(mask)
	if ip == nil || ip.To4() == nil {
		return 0, fmt.Errorf("invalid netmask %q", mask)
	}
	ones, bits := net.IPMask(ip.To4()).Size()
	if bits == 0 {
		return 0, fmt.Errorf("non-contiguous netmask %q", mask)
	}
	return ones, nil
}

func networkOf(ipStr, mask string) (string, error) {
	ip := net.ParseIP(ipStr)
	m := net.ParseIP(mask)
	if ip == nil || ip.To4() == nil {
		return "", fmt.Errorf("invalid IPv4 %q", ipStr)
	}
	if m == nil || m.To4() == nil {
		return "", fmt.Errorf("invalid netmask %q", mask)
	}
	return ip.To4().Mask(net.IPMask(m.To4())).String(), nil
}

// peerIP replicates the firmware's get_tun_remote_ip: last octet + 1 ("console is the next IP").
func peerIP(ipStr string) (string, error) {
	parts := strings.Split(strings.TrimSpace(ipStr), ".")
	if len(parts) != 4 {
		return "", fmt.Errorf("invalid IPv4 %q", ipStr)
	}
	last, err := strconv.Atoi(parts[3])
	if err != nil || last < 0 || last > 254 {
		return "", fmt.Errorf("cannot derive peer from %q", ipStr)
	}
	return fmt.Sprintf("%s.%s.%s.%d", parts[0], parts[1], parts[2], last+1), nil
}

func isIPv4(s string) bool { ip := net.ParseIP(s); return ip != nil && ip.To4() != nil }

// Derived exposes the computed tunnel values (peer, prefix, subnet, MSS) for tests/logging.
type Derived struct {
	Prefix  int
	PeerIP  string
	Subnet  string // network/prefix
	EffMTU  int    // min(WWANMTU, GREMTU)
	IPv4MSS int    // EffMTU - 40
	IPv6MSS int    // EffMTU - 60
}

func (p Params) Derive() (Derived, error) {
	p = p.withDefaults()
	var d Derived
	prefix, err := maskToPrefix(p.TunnelMask)
	if err != nil {
		return d, err
	}
	peer, err := peerIP(p.TunnelIP)
	if err != nil {
		return d, err
	}
	netw, err := networkOf(p.TunnelIP, p.TunnelMask)
	if err != nil {
		return d, err
	}
	d.Prefix = prefix
	d.PeerIP = peer
	d.Subnet = fmt.Sprintf("%s/%d", netw, prefix)
	d.EffMTU = p.WWANMTU
	if d.EffMTU > GREMTU {
		d.EffMTU = GREMTU
	}
	d.IPv4MSS = d.EffMTU - 40
	d.IPv6MSS = d.EffMTU - 60
	return d, nil
}

// ---------------------------------------------------------------- validation

// Validate reports every missing or invalid parameter at once (for failover mode).
func (p Params) Validate() error {
	p = p.withDefaults()
	var errs []string
	req := func(name, val string) {
		if strings.TrimSpace(val) == "" {
			errs = append(errs, "missing "+name)
		}
	}
	ipv4 := func(name, val string) {
		if val != "" && !isIPv4(val) {
			errs = append(errs, fmt.Sprintf("%s is not a valid IPv4 address: %q", name, val))
		}
	}
	req("LANIface", p.LANIface)
	req("LocalLANIP", p.LocalLANIP)
	req("GatewayIP", p.GatewayIP)
	req("TunnelIP", p.TunnelIP)
	req("TunnelMask", p.TunnelMask)
	req("CellIP", p.CellIP)
	req("CellMask", p.CellMask)
	ipv4("LocalLANIP", p.LocalLANIP)
	ipv4("GatewayIP", p.GatewayIP)
	ipv4("TunnelIP", p.TunnelIP)
	ipv4("CellIP", p.CellIP)
	ipv4("PrimaryDNS", p.PrimaryDNS)
	ipv4("SecondaryDNS", p.SecondaryDNS)
	if p.TunnelMask != "" {
		if _, err := maskToPrefix(p.TunnelMask); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if p.CellMask != "" {
		if _, err := maskToPrefix(p.CellMask); err != nil {
			errs = append(errs, "CellMask: "+err.Error())
		}
	}
	if p.TunnelIP != "" {
		if _, err := peerIP(p.TunnelIP); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("datapath params invalid: %s", strings.Join(errs, "; "))
}

// ---------------------------------------------------------------- builders

// BuildGRE: create the tunnel and bring it up. Mirrors activate_common (ip tunnel add … mode
// gre …) + the gre1 addressing/MTU in activate_ipv4, and uhg.ensure_gre.
func (p Params) BuildGRE(d Derived) []Command {
	p = p.withDefaults()
	return []Command{
		header("GRE tunnel to the UX7 over the LAN"),
		cmd("ip", "tunnel", "add", p.GREIface, "mode", "gre",
			"remote", p.GatewayIP, "local", p.LocalLANIP, "ttl", "255"),
		cmd("ip", "addr", "add", fmt.Sprintf("%s/%d", p.TunnelIP, d.Prefix), "dev", p.GREIface),
		cmd("ip", "link", "set", p.GREIface, "mtu", strconv.Itoa(GREMTU), "up"),
		cmd("sysctl", "-qw", "net.ipv4.ip_forward=1"),
		// firmware :304 — rule-aware route lookup for ICMP error responses
		cmd("sysctl", "-qw", "net.ipv4.icmp_errors_use_inbound_ifaddr=1"),
	}
}

// BuildWWAN: put the cellular IP on wwan0 and set its MTU (firmware activate_ipv4 failover
// branch: ip addr add $ipv4_address/$ipv4_netmask dev wwan0).
func (p Params) BuildWWAN() []Command {
	p = p.withDefaults()
	// The firmware brings wwan0 up here WITHOUT an MTU (activate_common:401) and sets the
	// MTU only later in activate_finalize (:456) — reproduced in BuildMSS, so no MTU here.
	return []Command{
		header("Cellular interface (address held by the ZTE firmware)"),
		cmd("ip", "addr", "add", fmt.Sprintf("%s/%s", p.CellIP, p.CellMask), "dev", p.WWANIface),
		cmd("ip", "link", "set", p.WWANIface, "up"),
	}
}

// BuildNAT: DNAT/SNAT bridging the GRE peer (UX7 side) onto the cellular IP. Exactly the
// firmware failover rules (activate_mbb_network_inet_interface.sh:268-275).
func (p Params) BuildNAT(d Derived) []Command {
	p = p.withDefaults()
	return []Command{
		header("NAT: bridge GRE peer <-> cellular wwan0"),
		cmd("iptables", "-t", "nat", "-A", "PREROUTING", "-i", p.WWANIface,
			"-d", p.CellIP, "-j", "DNAT", "--to-destination", d.PeerIP),
		cmd("iptables", "-t", "nat", "-A", "PREROUTING", "-i", p.GREIface,
			"-s", d.PeerIP, "-d", p.CellIP, "-j", "DNAT", "--to-destination", d.PeerIP),
		cmd("iptables", "-t", "nat", "-A", "POSTROUTING", "-o", p.GREIface,
			"-s", d.PeerIP, "-d", d.PeerIP, "-j", "SNAT", "--to-source", p.TunnelIP),
		cmd("iptables", "-t", "nat", "-A", "POSTROUTING", "-o", p.WWANIface,
			"-s", d.PeerIP, "-j", "SNAT", "--to-source", p.CellIP),
		cmd("iptables", "-t", "nat", "-A", "POSTROUTING", "-o", p.WWANIface,
			"-s", d.Subnet, "-j", "MASQUERADE"),
	}
}

// BuildFirewall: INPUT guard on wwan0 + the failover FORWARD rules + drop policy
// (firmware :260-261, :277-299; INT_IF = gre1 in failover).
func (p Params) BuildFirewall(d Derived) []Command {
	p = p.withDefaults()
	return []Command{
		header("Firewall: confine forwarding to GRE <-> wwan0"),
		cmd("iptables", "-A", "INPUT", "-i", p.WWANIface,
			"-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "ACCEPT"),
		cmd("iptables", "-A", "INPUT", "-i", p.WWANIface, "-j", "DROP"),
		cmd("iptables", "-A", "FORWARD", "-i", p.WWANIface, "-o", p.GREIface, "-d", d.PeerIP, "-j", "ACCEPT"),
		cmd("iptables", "-A", "FORWARD", "-i", p.GREIface, "-o", p.WWANIface, "-s", d.PeerIP, "-j", "ACCEPT"),
		cmd("iptables", "-A", "FORWARD", "-i", p.GREIface, "-o", p.GREIface, "-j", "ACCEPT"),
		cmd("iptables", "-A", "FORWARD", "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"),
		cmd("iptables", "-A", "FORWARD", "-i", p.GREIface, "-o", p.WWANIface, "-j", "ACCEPT"),
		cmd("iptables", "-P", "FORWARD", "DROP"),
	}
}

// BuildPolicyRouting: routing table 3 + rules (firmware :310-314).
// Note: the firmware uses the cellular ADDRESS as the table-3 default via (not a separate
// gateway); reproduced faithfully.
func (p Params) BuildPolicyRouting(d Derived) []Command {
	p = p.withDefaults()
	t := strconv.Itoa(p.RouteTable)
	return []Command{
		header("Policy routing (table " + t + ")"),
		cmd("ip", "route", "add", "table", t, "default", "via", p.CellIP),
		cmd("ip", "route", "add", "table", t, d.Subnet, "dev", p.GREIface),
		cmd("ip", "rule", "add", "iif", p.WWANIface, "table", t),
		cmd("ip", "rule", "add", "iif", p.GREIface, "table", t),
		cmd("ip", "rule", "add", "from", p.CellIP, "table", t),
	}
}

// BuildMSS: clamp TCP MSS so segments fit the narrower of WWAN/GRE MTU, both families
// (firmware activate_finalize:436-456; INT_IF = gre1).
func (p Params) BuildMSS(d Derived) []Command {
	p = p.withDefaults()
	return []Command{
		header(fmt.Sprintf("MSS clamp (eff MTU %d -> IPv4 MSS %d, IPv6 MSS %d)", d.EffMTU, d.IPv4MSS, d.IPv6MSS)),
		cmd("iptables", "-t", "mangle", "-A", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN",
			"-i", p.WWANIface, "-o", p.GREIface, "-j", "TCPMSS", "--set-mss", strconv.Itoa(d.IPv4MSS)),
		cmd("iptables", "-t", "mangle", "-A", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN",
			"-o", p.WWANIface, "-i", p.GREIface, "-j", "TCPMSS", "--clamp-mss-to-pmtu"),
		cmd("ip6tables", "-t", "mangle", "-A", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN",
			"-i", p.WWANIface, "-o", p.GREIface, "-j", "TCPMSS", "--set-mss", strconv.Itoa(d.IPv6MSS)),
		cmd("ip6tables", "-t", "mangle", "-A", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN",
			"-o", p.WWANIface, "-i", p.GREIface, "-j", "TCPMSS", "--clamp-mss-to-pmtu"),
		cmd("ip", "link", "set", "dev", p.WWANIface, "mtu", strconv.Itoa(p.WWANMTU)),
	}
}

// BuildDNS: host routes pinning the cellular DNS servers to wwan0 (firmware :383-390).
// The dnsmasq instance on gre1 is a separate concern (config file), not emitted here.
func (p Params) BuildDNS() []Command {
	p = p.withDefaults()
	var out []Command
	for _, dns := range []string{p.PrimaryDNS, p.SecondaryDNS} {
		if dns == "" || dns == p.CellIP {
			continue
		}
		out = append(out, cmd("ip", "route", "add", dns, "dev", p.WWANIface))
	}
	if len(out) > 0 {
		out = append([]Command{header("DNS: pin cellular resolvers to wwan0")}, out...)
	}
	return out
}

// Plan returns the full, ordered failover datapath as commands (no execution).
func Plan(mode Mode, p Params) ([]Command, error) {
	switch mode {
	case ModeFailover:
		// ok
	case ModePrimaryInternet:
		return nil, fmt.Errorf("datapath: operating mode %q is reserved but not implemented in Phase B", mode)
	default:
		return nil, fmt.Errorf("datapath: unknown operating mode %q", mode)
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	d, err := p.Derive()
	if err != nil {
		return nil, err
	}
	var out []Command
	out = append(out, p.BuildGRE(d)...)
	out = append(out, p.BuildWWAN()...)
	out = append(out, p.BuildPolicyRouting(d)...)
	out = append(out, p.BuildNAT(d)...)
	out = append(out, p.BuildFirewall(d)...)
	out = append(out, p.BuildMSS(d)...)
	out = append(out, p.BuildDNS()...)
	return out, nil
}

// RecoverPlan rebuilds the datapath after a tunnel loss: delete gre1 first, then the full
// plan (idempotent rebuild). Mirrors uhg.ensure_gre(force=True) + its 30 s maintenance loop.
// Detecting the loss (gre1 missing / peer unreachable) happens at runtime on the device;
// Phase B only produces the rebuild commands.
func RecoverPlan(mode Mode, p Params) ([]Command, error) {
	pd := p.withDefaults()
	plan, err := Plan(mode, p)
	if err != nil {
		return nil, err
	}
	pre := []Command{
		header("Recovery after tunnel loss: tear down the stale tunnel, then rebuild"),
		cmd("ip", "link", "del", pd.GREIface),
	}
	return append(pre, plan...), nil
}

// Teardown returns targeted deletes reversing Plan. Unlike the firmware's blanket
// `iptables -F` (which would also clear the ZTE firmware's own rules), this removes only
// the rules this package added, to coexist with the existing ZTE netfilter. (Coexistence
// on the real device is still an OPEN question — see README.)
func Teardown(p Params) ([]Command, error) {
	p = p.withDefaults()
	d, err := p.Derive()
	if err != nil {
		return nil, err
	}
	t := strconv.Itoa(p.RouteTable)
	out := []Command{
		header("Teardown (targeted, coexisting with the ZTE netfilter)"),
		cmd("ip", "link", "del", p.GREIface),
		cmd("ip", "addr", "flush", "dev", p.WWANIface),
		cmd("ip", "route", "flush", "table", t),
		cmd("ip", "rule", "del", "iif", p.WWANIface, "table", t),
		cmd("ip", "rule", "del", "iif", p.GREIface, "table", t),
		cmd("ip", "rule", "del", "from", p.CellIP, "table", t),
		cmd("iptables", "-t", "nat", "-D", "POSTROUTING", "-o", p.WWANIface, "-s", d.Subnet, "-j", "MASQUERADE"),
		cmd("iptables", "-t", "nat", "-D", "POSTROUTING", "-o", p.WWANIface, "-s", d.PeerIP, "-j", "SNAT", "--to-source", p.CellIP),
	}
	return out, nil
}

// Render prints a plan as a readable, copy-pasteable dry-run script. It is OUTPUT ONLY;
// the caller decides (later, outside Phase B) whether to ever run it.
func Render(cmds []Command) string {
	var b strings.Builder
	b.WriteString("# DRY-RUN — datapath plan (no command is executed)\n")
	for _, c := range cmds {
		if c.Tool == "#" {
			b.WriteString("\n" + c.String() + "\n")
			continue
		}
		b.WriteString(c.String())
		if c.Comment != "" {
			b.WriteString("   # " + c.Comment)
		}
		b.WriteString("\n")
	}
	return b.String()
}
