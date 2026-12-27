package ztesource

import (
	"errors"
	"testing"

	"g5ts-agent/internal/mapper"
)

func TestWANFromRaw_NativeIPv4(t *testing.T) {
	r := mapper.Raw{IP: map[string]string{
		"ipv4_address": "10.1.2.3", "ipv4_netmask": "255.255.255.0",
		"ipv4_dev_name": "wwan0",
	}, Traffic: map[string]string{"connect_status": "ipv4_connected"}}
	w := WANFromRaw(r, nil)
	if !w.Connected || w.Iface != "wwan0" || w.IP != "10.1.2.3" {
		t.Fatalf("native IPv4 not recognized: %+v", w)
	}
}

func TestWANFromRaw_CLATFallback(t *testing.T) {
	r := mapper.Raw{IP: map[string]string{
		"ipv4_address": "0", "ipv6_dev_name": "wan1",
	}, Traffic: map[string]string{"connect_status": "ipv6_connected"}}
	resolve := func(name string) (string, string, error) {
		if name == "v4-wan1" {
			return "192.190.0.1", "255.255.255.255", nil
		}
		return "", "", errors.New("no such interface")
	}
	w := WANFromRaw(r, resolve)
	if !w.Connected {
		t.Fatalf("CLAT fallback did not mark connected: %+v", w)
	}
	if w.Iface != "v4-wan1" || w.IP != "192.190.0.1" || w.Netmask != "255.255.255.255" {
		t.Fatalf("CLAT fallback fields wrong: %+v", w)
	}
}

func TestWANFromRaw_CLATFallback_NoResolver(t *testing.T) {
	r := mapper.Raw{IP: map[string]string{
		"ipv4_address": "0", "ipv6_dev_name": "wan1",
	}, Traffic: map[string]string{"connect_status": "ipv6_connected"}}
	w := WANFromRaw(r, nil)
	if w.Connected {
		t.Fatalf("expected not connected without a resolver: %+v", w)
	}
}

func TestWANFromRaw_CLATFallback_InterfaceAbsent(t *testing.T) {
	r := mapper.Raw{IP: map[string]string{
		"ipv4_address": "0", "ipv6_dev_name": "wan1",
	}, Traffic: map[string]string{"connect_status": "ipv6_connected"}}
	resolve := func(name string) (string, string, error) { return "", "", errors.New("not found") }
	w := WANFromRaw(r, resolve)
	if w.Connected {
		t.Fatalf("expected not connected when the CLAT interface is absent: %+v", w)
	}
}

func TestWANFromRaw_NotConnectedAtAll(t *testing.T) {
	r := mapper.Raw{IP: map[string]string{"ipv4_address": "0"},
		Traffic: map[string]string{"connect_status": "disconnected"}}
	w := WANFromRaw(r, func(string) (string, string, error) { return "1.2.3.4", "255.255.255.255", nil })
	if w.Connected {
		t.Fatalf("CLAT fallback must not kick in when nothing is connected: %+v", w)
	}
}
