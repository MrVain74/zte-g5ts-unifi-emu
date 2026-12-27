package agent

import (
	"net"
	"testing"

	"g5ts-agent/internal/netmode"
)

// errResolver always fails, simulating "WAN peer not discovered yet".
type errResolver struct{}

func (errResolver) Resolve() (string, error) { return "", errResolverErr }
func (errResolver) Mode() netmode.Mode       { return netmode.ModeWAN }

var errResolverErr = &resolveError{}

type resolveError struct{}

func (*resolveError) Error() string { return "no peer yet" }

// TestWANModeAdoptionThroughStateMachine: with a WAN resolver producing a real IPv6
// link-local inform URL, the full adoption handshake still completes. The in-process fake
// controller ignores the URL, so this isolates the mode plumbing + state machine from real
// link-local networking (which needs a device — see roadmap).
func TestWANModeAdoptionThroughStateMachine(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	mac, _ := net.ParseMAC("02:00:00:00:00:02")
	a.Resolver = netmode.WANResolver{Iface: "eth0", Peers: netmode.StaticPeers{MAC: mac}}

	// sanity: the resolver yields the expected link-local inform URL
	url, err := a.Resolver.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if url != "http://[fe80::ff:fe00:2%25eth0]:8080/inform" {
		t.Fatalf("unexpected WAN inform URL: %s", url)
	}

	for i := 0; i < 4; i++ {
		if err := a.InformOnce(); err != nil {
			t.Fatal(err)
		}
	}
	if a.Status != StatusConnected {
		t.Fatalf("WAN-mode adoption did not reach connected: %s", a.Status)
	}
}

// TestResolverErrorMarksUnreachable: a failing resolver must not crash the loop; it marks
// the agent unreachable and returns the error so the caller retries next tick.
func TestResolverErrorMarksUnreachable(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	a.Resolver = errResolver{}
	if err := a.InformOnce(); err == nil {
		t.Fatal("expected an error from a failing resolver")
	}
	if a.Status != StatusUnreachable {
		t.Errorf("status = %s, want unreachable", a.Status)
	}
}

// TestLANModeUnchanged: a LAN resolver behaves exactly like the plain InformURL path.
func TestLANModeUnchanged(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	a.Resolver = netmode.LANResolver{URL: "http://192.168.1.1:8080/inform"}
	for i := 0; i < 4; i++ {
		if err := a.InformOnce(); err != nil {
			t.Fatal(err)
		}
	}
	if a.Status != StatusConnected {
		t.Fatalf("LAN-mode adoption did not reach connected: %s", a.Status)
	}
}
