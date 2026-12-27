package hostinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLANGateway(t *testing.T) {
	const head = "Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT\n"
	for _, c := range []struct{ name, routes, fallback, want string }{
		{"default route in subnet", "eth0 00000000 0132A8C0 0003 0 0 0 00000000 0 0 0\n", "", "192.168.50.1"},
		{"cellular default route is ignored", "rmnet0 00000000 291E140A 0003 0 0 0 00000000 0 0 0\n", "192.168.50.1", "192.168.50.1"},
		{"controller in another subnet", "", "192.168.1.1", ""},
		{"host name as fallback", "", "unifi", ""},
	} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "net"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "net/route"), []byte(head+c.routes), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := LANGateway(dir, "192.168.50.20", "255.255.255.0", c.fallback); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if got := LANGateway(t.TempDir(), "", "", ""); got != "" {
		t.Errorf("no address: %q", got)
	}
}
