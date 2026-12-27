package ztesource

import (
	"net"
	"strconv"
	"strings"

	"g5ts-agent/internal/mapper"
)

// WAN is the current cellular uplink as held by the ZTE firmware (input of the data plane).
type WAN struct {
	Connected  bool // data call up AND a usable IPv4 address present
	Iface      string
	IP         string
	Netmask    string
	Gateway    string
	DNS1, DNS2 string
	MTU        int // 0 = unknown
}

func ip4(s string) string {
	if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil && ip.To4() != nil && !ip.IsUnspecified() {
		return ip.To4().String()
	}
	return ""
}

// IfaceIPv4 resolves the live IPv4 address and netmask of a network interface, dotted
// decimal (e.g. hostinfo.InterfaceIPv4). An error or empty ip means "not present/no
// IPv4 on it".
type IfaceIPv4 func(name string) (ip, mask string, err error)

// WANFromRaw extracts the uplink from a status read. Invalid values become empty.
//
// resolveIface is only consulted for the 464XLAT fallback below; pass nil to skip it
// (e.g. in tests that do not exercise that path).
//
// 464XLAT fallback: some mobile APNs (observed live on a Telekom.de G5TS) hand out only
// an IPv6 address on the real uplink (ipv4_address stays "0", connect_status reports
// "ipv6_connected") while the ZTE firmware's own CLAT already translates IPv4 traffic
// over it, exposing a synthetic point-to-point IPv4 address on an interface named
// "v4-<ipv6_dev_name>" (e.g. "v4-wan1"). ubus never reports this pairing itself, so it
// has to be read directly from the OS. The existing /32-style WWAN handling in
// internal/datapath already matches this (the real cellular interface is /32 too, see
// BuildWWAN/BuildPolicyRouting) — this fallback only has to find the interface and its
// address, nothing downstream changes.
func WANFromRaw(r mapper.Raw, resolveIface IfaceIPv4) WAN {
	w := WAN{
		IP: ip4(r.IP["ipv4_address"]), Netmask: ip4(r.IP["ipv4_netmask"]), Gateway: ip4(r.IP["ipv4_gateway"]),
		DNS1: ip4(r.IP["ipv4_dns_prefer"]), DNS2: ip4(r.IP["ipv4_dns_standby"]),
	}
	if d := r.IP["ipv4_dev_name"]; ValidIface(d) {
		w.Iface = d
	}
	w.MTU, _ = strconv.Atoi(r.IP["mtu"])
	w.Connected = w.IP != "" && mapper.Connected(r.Traffic["connect_status"])

	if !w.Connected && resolveIface != nil {
		if v6 := r.IP["ipv6_dev_name"]; ValidIface(v6) && mapper.Connected(r.Traffic["connect_status"]) {
			clat := "v4-" + v6
			if ip, mask, err := resolveIface(clat); err == nil && ip != "" {
				w.Iface, w.IP, w.Netmask, w.Gateway = clat, ip, mask, ""
				w.Connected = true
			}
		}
	}
	return w
}
