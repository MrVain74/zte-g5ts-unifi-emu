package netmode

import (
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func mustMAC(t *testing.T, s string) net.HardwareAddr {
	t.Helper()
	m, err := net.ParseMAC(s)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestEUI64LinkLocal uses an example MAC as the vector,
// matching the firmware's mac_to_ipv6_linklocal().
func TestEUI64LinkLocal(t *testing.T) {
	cases := map[string]string{
		"02:00:00:00:00:02": "fe80::ff:fe00:2", // example controller
		"02:00:00:00:00:01": "fe80::ff:fe00:1",      // locally-administered (02 ^ 02 = 00)
		"00:00:00:00:00:00": "fe80::200:ff:fe00:0",       // U/L flip -> 02
	}
	for macStr, want := range cases {
		ll, err := EUI64LinkLocal(mustMAC(t, macStr))
		if err != nil {
			t.Fatal(err)
		}
		if ll.String() != want {
			t.Errorf("EUI64(%s) = %s, want %s", macStr, ll.String(), want)
		}
		if !ll.IsLinkLocalUnicast() {
			t.Errorf("EUI64(%s) is not link-local", macStr)
		}
	}
}

func TestEUI64BadMAC(t *testing.T) {
	if _, err := EUI64LinkLocal(net.HardwareAddr{1, 2, 3}); err == nil {
		t.Error("expected error for non-6-byte MAC")
	}
}

func TestInformURLLinkLocalHasEncodedZone(t *testing.T) {
	ll, _ := EUI64LinkLocal(mustMAC(t, "02:00:00:00:00:02"))
	got, err := InformURL(ll, "eth0", 8080)
	if err != nil {
		t.Fatal(err)
	}
	want := "http://[fe80::ff:fe00:2%25eth0]:8080/inform"
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// must parse and preserve the zone for Go's HTTP client
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if u.Hostname() != "fe80::ff:fe00:2%eth0" {
		t.Errorf("parsed host = %q", u.Hostname())
	}
}

func TestInformURLLinkLocalNeedsZone(t *testing.T) {
	ll, _ := EUI64LinkLocal(mustMAC(t, "02:00:00:00:00:02"))
	if _, err := InformURL(ll, "", 8080); err == nil {
		t.Error("link-local without a zone must error")
	}
}

func TestInformURLIPv4(t *testing.T) {
	a, err := netip.ParseAddr("192.168.1.1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := InformURL(a, "", 8080)
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://192.168.1.1:8080/inform" {
		t.Errorf("got %s", got)
	}
}

func TestLANResolver(t *testing.T) {
	r := LANResolver{URL: "http://192.168.1.1:8080/inform"}
	got, err := r.Resolve()
	if err != nil || got != "http://192.168.1.1:8080/inform" {
		t.Errorf("got %q err %v", got, err)
	}
	if r.Mode() != ModeLAN {
		t.Error("mode should be lan")
	}
	if _, err := (LANResolver{}).Resolve(); err == nil {
		t.Error("empty LAN URL should error")
	}
}

func TestWANResolverWithStaticPeer(t *testing.T) {
	r := WANResolver{Iface: "eth0", Peers: StaticPeers{MAC: mustMAC(t, "02:00:00:00:00:02")}}
	got, err := r.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://[fe80::ff:fe00:2%25eth0]:8080/inform" {
		t.Errorf("got %s", got)
	}
	if r.Mode() != ModeWAN {
		t.Error("mode should be wan")
	}
}

func TestWANResolverErrors(t *testing.T) {
	if _, err := (WANResolver{Peers: StaticPeers{MAC: mustMAC(t, "02:00:00:00:00:02")}}).Resolve(); err == nil {
		t.Error("missing iface should error")
	}
	if _, err := (WANResolver{Iface: "eth0"}).Resolve(); err == nil {
		t.Error("missing PeerSource should error")
	}
	if _, err := (WANResolver{Iface: "eth0", Peers: StaticPeers{}}).Resolve(); err == nil {
		t.Error("empty static MAC should error")
	}
}

func TestArpPeersParsing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "arp")
	content := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"192.168.9.9      0x1         0x0         00:00:00:00:00:00     *        eth0\n" +
		"192.168.9.2      0x1         0x2         02:00:00:00:00:02     *        eth0\n" +
		"192.168.9.3      0x1         0x2         aa:bb:cc:dd:ee:ff     *        wwan0\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	mac, err := ArpPeers{Path: path}.DirectLinkMAC("eth0")
	if err != nil {
		t.Fatal(err)
	}
	if mac.String() != "02:00:00:00:00:02" {
		t.Errorf("got %s, want the complete eth0 entry", mac)
	}
	if _, err := (ArpPeers{Path: path}).DirectLinkMAC("eth9"); err == nil {
		t.Error("unknown iface should error")
	}
}
