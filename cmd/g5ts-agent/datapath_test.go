package main

import (
	"testing"

	"g5ts-agent/internal/ztesource"
)

const sysCfg = "mbb.gre.tunnel.ip=100.127.125.128\nmbb.gre.tunnel.netmask=255.255.255.254\n"

func TestWantedDatapath(t *testing.T) {
	up := ztesource.WAN{Connected: true, Iface: "rmnet_data0", IP: "10.20.30.40", Gateway: "10.20.30.41", MTU: 1428}
	c, why := wantedDatapath(true, sysCfg, up, "192.168.1.50", "192.168.1.1")
	if c == nil {
		t.Fatalf("nil: %s", why)
	}
	if c.TunnelIP != "100.127.125.128" || c.WWAN != "rmnet_data0" || c.CellGW != "10.20.30.41" || c.WWANMTU != 1428 {
		t.Fatalf("unexpected %+v", *c)
	}
	if _, err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	down := up
	down.Connected = false
	for name, f := range map[string]func() bool{
		"not adopted": func() bool { c, _ := wantedDatapath(false, sysCfg, up, "1.1.1.1", "1.1.1.2"); return c == nil },
		"no tunnel":   func() bool { c, _ := wantedDatapath(true, "", up, "1.1.1.1", "1.1.1.2"); return c == nil },
		"no remote":   func() bool { c, _ := wantedDatapath(true, sysCfg, up, "1.1.1.1", ""); return c == nil },
		"uplink down": func() bool { c, _ := wantedDatapath(true, sysCfg, down, "1.1.1.1", "1.1.1.2"); return c == nil },
		"other mode": func() bool {
			c, _ := wantedDatapath(true, sysCfg+"mbb.mode=primary_internet", up, "1.1.1.1", "1.1.1.2")
			return c == nil
		},
		"failover set": func() bool {
			c, _ := wantedDatapath(true, sysCfg+"mbb.mode=failover", up, "1.1.1.1", "1.1.1.2")
			return c != nil
		},
	} {
		if !f() {
			t.Errorf("%s: wrong decision", name)
		}
	}
}

func TestGRERemote(t *testing.T) {
	for _, c := range [][3]string{
		{"", "http://192.168.1.1:8080/inform", "192.168.1.1"},
		{"10.0.0.1", "http://192.168.1.1:8080/inform", "10.0.0.1"},
		{"", "http://unifi:8080/inform", ""},
		{"", "http://[fe80::1%25eth0]:8080/inform", ""},
	} {
		if got := greRemote(c[0], c[1]); got != c[2] {
			t.Errorf("greRemote(%q,%q)=%q want %q", c[0], c[1], got, c[2])
		}
	}
}
