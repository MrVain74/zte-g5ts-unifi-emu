package main

import (
	"net"
	"net/url"

	"g5ts-agent/internal/datapath"
	"g5ts-agent/internal/kv"
	"g5ts-agent/internal/ztesource"
)

// greRemote returns the UX7 end of the tunnel: the explicit flag, else the host of the
// inform URL if that is an IPv4 address ("" = unknown).
func greRemote(flagValue, informURL string) string {
	if flagValue != "" {
		return flagValue
	}
	u, err := url.Parse(informURL)
	if err != nil {
		return ""
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.To4() != nil {
		return ip.String()
	}
	return ""
}

// wantedDatapath combines the controller config, the uplink status and the addresses into
// the datapath inputs. nil means that there must be no datapath now; the text says why.
func wantedDatapath(adopted bool, systemCfg string, w ztesource.WAN, localIP, remoteIP string) (*datapath.Coex, string) {
	cfg := kv.Parse(systemCfg)
	switch {
	case !adopted:
		return nil, "not adopted"
	case cfg["mbb.mode"] != "" && cfg["mbb.mode"] != string(datapath.ModeFailover):
		return nil, "operating mode " + cfg["mbb.mode"] + " is not supported"
	case cfg["mbb.gre.tunnel.ip"] == "" || cfg["mbb.gre.tunnel.netmask"] == "":
		return nil, "controller has not assigned a tunnel address"
	case remoteIP == "" || localIP == "":
		return nil, "address of the UX7 or own address unknown"
	case !w.Connected || w.Iface == "":
		return nil, "cellular uplink not connected"
	}
	return &datapath.Coex{
		LocalIP: localIP, RemoteIP: remoteIP,
		TunnelIP: cfg["mbb.gre.tunnel.ip"], TunnelMask: cfg["mbb.gre.tunnel.netmask"],
		WWAN: w.Iface, CellIP: w.IP, CellGW: w.Gateway, WWANMTU: w.MTU,
	}, ""
}
