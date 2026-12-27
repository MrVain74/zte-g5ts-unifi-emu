// Package netmode holds the ONLY parts that differ between the two operating modes:
// how the inform target (the UX7) is located and addressed. Everything else — ZTE data
// source, mbb mapping, auth, payload, adoption state machine — is shared in the other
// packages and is identical for both modes.
//
//	Mode LAN: the G5TS sits on a UX7 LAN port; the agent informs the UX7's LAN IP over L3.
//	          (This is the already-proven path; behaviour is unchanged.)
//	Mode WAN: the G5TS is cabled to the UX7 WAN port; the agent informs the directly
//	          attached peer over its IPv6 link-local address, exactly as the original
//	          U5G Max does (get_direct_link_mac -> mac_to_ipv6_linklocal -> set-inform).
//
// A Resolver turns a mode into a concrete inform URL. The agent only ever calls Resolve().
package netmode

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
)

const DefaultInformPort = 8080

// Mode is the selected operating mode.
type Mode string

const (
	ModeLAN Mode = "lan"
	ModeWAN Mode = "wan"
)

// EUI64LinkLocal builds the IPv6 link-local address of a neighbour from its MAC, matching
// the firmware's mac_to_ipv6_linklocal(): flip the U/L bit of the first octet, insert
// 0xFF 0xFE in the middle → fe80::{b1^0x02}{b2}:{b3}ff:fe{b4}:{b5}{b6}.
func EUI64LinkLocal(mac net.HardwareAddr) (netip.Addr, error) {
	if len(mac) != 6 {
		return netip.Addr{}, fmt.Errorf("netmode: MAC must be 6 bytes, got %d", len(mac))
	}
	var a [16]byte
	a[0] = 0xfe
	a[1] = 0x80
	// a[2..7] stay zero (fe80::/64)
	a[8] = mac[0] ^ 0x02
	a[9] = mac[1]
	a[10] = mac[2]
	a[11] = 0xff
	a[12] = 0xfe
	a[13] = mac[3]
	a[14] = mac[4]
	a[15] = mac[5]
	return netip.AddrFrom16(a), nil
}

// InformURL builds the inform URL. For an IPv6 link-local address the interface zone is
// required and is written percent-encoded (%25<zone>) per RFC 6874 so Go's net/url and the
// HTTP client dial it correctly.
func InformURL(addr netip.Addr, zone string, port int) (string, error) {
	if !addr.IsValid() {
		return "", fmt.Errorf("netmode: invalid address")
	}
	if addr.Is6() && addr.IsLinkLocalUnicast() {
		if zone == "" {
			return "", fmt.Errorf("netmode: IPv6 link-local needs an interface zone")
		}
		return fmt.Sprintf("http://[%s%%25%s]:%d/inform", addr.String(), zone, port), nil
	}
	if addr.Is6() {
		return fmt.Sprintf("http://[%s]:%d/inform", addr.String(), port), nil
	}
	return fmt.Sprintf("http://%s:%d/inform", addr.String(), port), nil
}

// Resolver yields the concrete inform URL for the active mode.
type Resolver interface {
	Resolve() (string, error)
	Mode() Mode
}

// LANResolver returns a fixed, pre-known inform URL (unchanged L3 path).
type LANResolver struct{ URL string }

func (r LANResolver) Resolve() (string, error) {
	if r.URL == "" {
		return "", fmt.Errorf("netmode: LAN mode needs an inform URL")
	}
	return r.URL, nil
}
func (r LANResolver) Mode() Mode { return ModeLAN }

// PeerSource finds the MAC of the directly attached UX7 on an interface.
type PeerSource interface {
	DirectLinkMAC(iface string) (net.HardwareAddr, error)
}

// StaticPeers returns a fixed MAC (manual override / tests).
type StaticPeers struct{ MAC net.HardwareAddr }

func (s StaticPeers) DirectLinkMAC(string) (net.HardwareAddr, error) {
	if len(s.MAC) != 6 {
		return nil, fmt.Errorf("netmode: no static peer MAC configured")
	}
	return s.MAC, nil
}

// ArpPeers discovers the peer MAC from the kernel neighbour table (/proc/net/arp),
// returning the first complete entry on the given interface. NOTE: this is the dev-host
// stand-in for the firmware's `brctl showmacs br0`; the exact uplink interface/semantics on
// the real device are still OFFEN and need a device test.
type ArpPeers struct{ Path string } // Path defaults to /proc/net/arp

func (p ArpPeers) DirectLinkMAC(iface string) (net.HardwareAddr, error) {
	path := p.Path
	if path == "" {
		path = "/proc/net/arp"
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan() // header: IP address  HW type  Flags  HW address  Mask  Device
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 6 {
			continue
		}
		hw, dev := fields[3], fields[5]
		if dev != iface || hw == "00:00:00:00:00:00" {
			continue
		}
		mac, err := net.ParseMAC(hw)
		if err != nil {
			continue
		}
		return mac, nil
	}
	return nil, fmt.Errorf("netmode: no neighbour found on %s in %s", iface, path)
}

// WANResolver discovers the direct-link peer MAC, converts it to a link-local address, and
// builds the inform URL with the interface zone.
type WANResolver struct {
	Iface string
	Peers PeerSource
	Port  int // 0 -> DefaultInformPort
}

func (r WANResolver) Resolve() (string, error) {
	if r.Iface == "" {
		return "", fmt.Errorf("netmode: WAN mode needs an interface")
	}
	if r.Peers == nil {
		return "", fmt.Errorf("netmode: WAN mode needs a PeerSource")
	}
	mac, err := r.Peers.DirectLinkMAC(r.Iface)
	if err != nil {
		return "", fmt.Errorf("netmode: peer discovery on %s: %w", r.Iface, err)
	}
	ll, err := EUI64LinkLocal(mac)
	if err != nil {
		return "", err
	}
	port := r.Port
	if port == 0 {
		port = DefaultInformPort
	}
	return InformURL(ll, r.Iface, port)
}
func (r WANResolver) Mode() Mode { return ModeWAN }
