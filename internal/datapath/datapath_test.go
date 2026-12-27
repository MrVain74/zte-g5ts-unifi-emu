package datapath

import (
	"strings"
	"testing"
)

// sample uses the values documented in unifi-hotspot-gateway/docs/architecture.md
// (tunnel 100.127.125.128/31, peer .129) plus a plausible cellular link.
func sample() Params {
	return Params{
		LANIface:     "eth0",
		LocalLANIP:   "192.168.1.50",
		GatewayIP:    "192.168.1.1", // UX7
		GREIface:     "gre1",
		TunnelIP:     "100.127.125.128",
		TunnelMask:   "255.255.255.254", // /31
		WWANIface:    "wwan0",
		CellIP:       "10.11.12.13",
		CellMask:     "255.255.255.252",
		PrimaryDNS:   "8.8.8.8",
		SecondaryDNS: "1.1.1.1",
		WWANMTU:      1500,
		RouteTable:   3,
	}
}

func planString(t *testing.T, mode Mode, p Params) string {
	t.Helper()
	cmds, err := Plan(mode, p)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return Render(cmds)
}

func mustContain(t *testing.T, haystack string, needles ...string) {
	t.Helper()
	for _, n := range needles {
		if !strings.Contains(haystack, n) {
			t.Errorf("expected plan to contain:\n  %s\n--- full plan ---\n%s", n, haystack)
		}
	}
}

func TestDerive(t *testing.T) {
	d, err := sample().Derive()
	if err != nil {
		t.Fatal(err)
	}
	if d.PeerIP != "100.127.125.129" {
		t.Errorf("PeerIP = %s, want 100.127.125.129", d.PeerIP)
	}
	if d.Prefix != 31 {
		t.Errorf("Prefix = %d, want 31", d.Prefix)
	}
	if d.Subnet != "100.127.125.128/31" {
		t.Errorf("Subnet = %s, want 100.127.125.128/31", d.Subnet)
	}
	if d.EffMTU != 1476 || d.IPv4MSS != 1436 || d.IPv6MSS != 1416 {
		t.Errorf("MTU/MSS = %d/%d/%d, want 1476/1436/1416", d.EffMTU, d.IPv4MSS, d.IPv6MSS)
	}
}

func TestDeriveLowModemMTU(t *testing.T) {
	p := sample()
	p.WWANMTU = 1400 // modem below GRE MTU -> EffMTU follows the modem
	d, _ := p.Derive()
	if d.EffMTU != 1400 || d.IPv4MSS != 1360 || d.IPv6MSS != 1340 {
		t.Errorf("got %d/%d/%d, want 1400/1360/1340", d.EffMTU, d.IPv4MSS, d.IPv6MSS)
	}
}

func TestPlanGRE(t *testing.T) {
	s := planString(t, ModeFailover, sample())
	mustContain(t, s,
		"ip tunnel add gre1 mode gre remote 192.168.1.1 local 192.168.1.50 ttl 255",
		"ip addr add 100.127.125.128/31 dev gre1",
		"ip link set gre1 mtu 1476 up",
		"sysctl -qw net.ipv4.ip_forward=1",
	)
}

func TestPlanWWAN(t *testing.T) {
	s := planString(t, ModeFailover, sample())
	mustContain(t, s,
		"ip addr add 10.11.12.13/255.255.255.252 dev wwan0",
		"ip link set wwan0 up",           // brought up without MTU (firmware activate_common)
		"ip link set dev wwan0 mtu 1500", // MTU set later (firmware activate_finalize)
	)
	// wwan0 MTU must be set exactly once (no duplicate from BuildWWAN)
	if n := strings.Count(s, "dev wwan0 mtu 1500"); n != 1 {
		t.Errorf("wwan0 MTU set %d times, want exactly 1", n)
	}
}

func TestPlanNAT(t *testing.T) {
	mustContain(t, planString(t, ModeFailover, sample()),
		"iptables -t nat -A PREROUTING -i wwan0 -d 10.11.12.13 -j DNAT --to-destination 100.127.125.129",
		"iptables -t nat -A PREROUTING -i gre1 -s 100.127.125.129 -d 10.11.12.13 -j DNAT --to-destination 100.127.125.129",
		"iptables -t nat -A POSTROUTING -o gre1 -s 100.127.125.129 -d 100.127.125.129 -j SNAT --to-source 100.127.125.128",
		"iptables -t nat -A POSTROUTING -o wwan0 -s 100.127.125.129 -j SNAT --to-source 10.11.12.13",
		"iptables -t nat -A POSTROUTING -o wwan0 -s 100.127.125.128/31 -j MASQUERADE",
	)
}

func TestPlanFirewall(t *testing.T) {
	mustContain(t, planString(t, ModeFailover, sample()),
		"iptables -A INPUT -i wwan0 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT",
		"iptables -A INPUT -i wwan0 -j DROP",
		"iptables -A FORWARD -i wwan0 -o gre1 -d 100.127.125.129 -j ACCEPT",
		"iptables -A FORWARD -i gre1 -o wwan0 -s 100.127.125.129 -j ACCEPT",
		"iptables -A FORWARD -i gre1 -o gre1 -j ACCEPT",
		"iptables -P FORWARD DROP",
	)
}

func TestPlanPolicyRouting(t *testing.T) {
	mustContain(t, planString(t, ModeFailover, sample()),
		"ip route add table 3 default via 10.11.12.13",
		"ip route add table 3 100.127.125.128/31 dev gre1",
		"ip rule add iif wwan0 table 3",
		"ip rule add iif gre1 table 3",
		"ip rule add from 10.11.12.13 table 3",
	)
}

func TestPlanMSS(t *testing.T) {
	mustContain(t, planString(t, ModeFailover, sample()),
		"iptables -t mangle -A FORWARD -p tcp --tcp-flags SYN,RST SYN -i wwan0 -o gre1 -j TCPMSS --set-mss 1436",
		"iptables -t mangle -A FORWARD -p tcp --tcp-flags SYN,RST SYN -o wwan0 -i gre1 -j TCPMSS --clamp-mss-to-pmtu",
		"ip6tables -t mangle -A FORWARD -p tcp --tcp-flags SYN,RST SYN -i wwan0 -o gre1 -j TCPMSS --set-mss 1416",
	)
}

func TestPlanDNS(t *testing.T) {
	mustContain(t, planString(t, ModeFailover, sample()),
		"ip route add 8.8.8.8 dev wwan0",
		"ip route add 1.1.1.1 dev wwan0",
	)
}

func TestValidateMissing(t *testing.T) {
	_, err := Plan(ModeFailover, Params{})
	if err == nil {
		t.Fatal("expected validation error for empty params")
	}
	for _, want := range []string{"missing LANIface", "missing TunnelIP", "missing CellIP"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should mention %q; got: %v", want, err)
		}
	}
}

func TestValidateInvalidIP(t *testing.T) {
	p := sample()
	p.TunnelIP = "not-an-ip"
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "TunnelIP") {
		t.Errorf("expected TunnelIP error, got %v", err)
	}
	p = sample()
	p.TunnelMask = "255.0.255.0" // non-contiguous
	if err := p.Validate(); err == nil {
		t.Error("expected non-contiguous netmask error")
	}
}

func TestPrimaryInternetNotImplemented(t *testing.T) {
	if _, err := Plan(ModePrimaryInternet, sample()); err == nil {
		t.Error("primary_internet must report not-implemented in Phase B")
	}
	if _, err := Plan("bogus", sample()); err == nil {
		t.Error("unknown mode must error")
	}
}

func TestRecoverPlanStartsWithDelete(t *testing.T) {
	cmds, err := RecoverPlan(ModeFailover, sample())
	if err != nil {
		t.Fatal(err)
	}
	// first real command must delete the stale tunnel, then rebuild it
	var firstReal Command
	for _, c := range cmds {
		if c.Tool != "#" {
			firstReal = c
			break
		}
	}
	if firstReal.String() != "ip link del gre1" {
		t.Errorf("recovery should start by deleting gre1, got %q", firstReal.String())
	}
	if !strings.Contains(Render(cmds), "ip tunnel add gre1 mode gre") {
		t.Error("recovery should rebuild the tunnel")
	}
}

func TestTeardownTargetedNotBlanket(t *testing.T) {
	cmds, err := Teardown(sample())
	if err != nil {
		t.Fatal(err)
	}
	s := Render(cmds)
	mustContain(t, s, "ip link del gre1", "ip rule del iif wwan0 table 3")
	// must NOT use a blanket flush that would clear the ZTE firmware's own rules
	if strings.Contains(s, "iptables -F") || strings.Contains(s, "-t nat -F") {
		t.Error("teardown must not blanket-flush iptables (would break ZTE netfilter)")
	}
}

func TestPlanIsDeterministic(t *testing.T) {
	a := planString(t, ModeFailover, sample())
	b := planString(t, ModeFailover, sample())
	if a != b {
		t.Error("Plan output must be deterministic for identical params")
	}
}

func TestRenderIsOutputOnly(t *testing.T) {
	s := planString(t, ModeFailover, sample())
	if !strings.HasPrefix(s, "# DRY-RUN") {
		t.Error("rendered plan must be marked DRY-RUN")
	}
}

// --- Phase C: fidelity against activate_mbb_network_inet_interface.sh ---

// Firmware :302 and :304 both set these sysctls in the failover path.
func TestPlanSysctls(t *testing.T) {
	mustContain(t, planString(t, ModeFailover, sample()),
		"sysctl -qw net.ipv4.ip_forward=1",
		"sysctl -qw net.ipv4.icmp_errors_use_inbound_ifaddr=1",
	)
}

// The firmware does NOT set rp_filter; only the uhg Python reference does (ensure_gre).
// We follow the firmware, so rp_filter must be absent.
func TestNoRpFilterFromUHG(t *testing.T) {
	if strings.Contains(planString(t, ModeFailover, sample()), "rp_filter") {
		t.Error("rp_filter is uhg-specific and not in the firmware; must not be emitted")
	}
}

// Firmware :383-390 skips a DNS server equal to the cellular address.
func TestDNSSkipsCellIP(t *testing.T) {
	p := sample()
	p.PrimaryDNS = p.CellIP // must be skipped
	p.SecondaryDNS = "9.9.9.9"
	cmds := p.BuildDNS()
	s := Render(cmds)
	if strings.Contains(s, "ip route add "+p.CellIP+" dev wwan0") {
		t.Error("a DNS server equal to the cellular IP must be skipped")
	}
	if !strings.Contains(s, "ip route add 9.9.9.9 dev wwan0") {
		t.Error("the other DNS server must still get a host route")
	}
}

// FORWARD rules must be appended in the firmware's order (:277-299), since append order
// within a chain is significant.
func TestForwardRuleOrder(t *testing.T) {
	d, _ := sample().Derive()
	var fwd []string
	for _, c := range sample().BuildFirewall(d) {
		if c.Tool == "iptables" && len(c.Args) >= 2 && c.Args[0] == "-A" && c.Args[1] == "FORWARD" {
			fwd = append(fwd, c.String())
		}
	}
	want := []string{
		"iptables -A FORWARD -i wwan0 -o gre1 -d 100.127.125.129 -j ACCEPT",
		"iptables -A FORWARD -i gre1 -o wwan0 -s 100.127.125.129 -j ACCEPT",
		"iptables -A FORWARD -i gre1 -o gre1 -j ACCEPT",
		"iptables -A FORWARD -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT",
		"iptables -A FORWARD -i gre1 -o wwan0 -j ACCEPT",
	}
	if len(fwd) != len(want) {
		t.Fatalf("got %d FORWARD rules, want %d:\n%v", len(fwd), len(want), fwd)
	}
	for i := range want {
		if fwd[i] != want[i] {
			t.Errorf("FORWARD rule %d:\n got %q\nwant %q", i, fwd[i], want[i])
		}
	}
}
