package agent

import (
	"encoding/json"
	"testing"

	"g5ts-agent/internal/inform"
	"g5ts-agent/internal/payload"
	"g5ts-agent/internal/ztesource"
)

const testAuthkey = "0123456789abcdef0123456789abcdef"

// fakeController simulates a UniFi controller driving the adoption sequence. It encrypts
// each reply with the same key the device used to send (default key until it has issued the
// authkey), exactly as a real controller does.
type fakeController struct {
	t          *testing.T
	calls      int
	issuedKey  string
	cfgVersion string
	deviceMAC  string
	// scripted overrides for error-path tests: if set, returned verbatim
	forceStatus int
}

func (f *fakeController) reply(sendKey string, msg map[string]any) (int, []byte) {
	body, _ := json.Marshal(msg)
	mac, _ := inform.MACBytes(f.deviceMAC)
	pkt, err := inform.Encode(body, mac, sendKey, inform.EncodeOpts{GCM: true, Compress: false})
	if err != nil {
		f.t.Fatalf("fake controller encode: %v", err)
	}
	return 200, pkt
}

func (f *fakeController) Post(url string, reqBody []byte) (int, []byte, error) {
	f.calls++
	if f.forceStatus != 0 {
		return f.forceStatus, nil, nil
	}
	switch f.calls {
	case 1:
		// device on default key -> pending adoption
		return 404, nil, nil
	case 2:
		// operator adopts: deliver the authkey, encrypted with the DEFAULT key
		f.issuedKey = testAuthkey
		f.cfgVersion = "cafe0001"
		return int2(f.reply(inform.DefaultAuthkey, map[string]any{
			"_type":    "setparam",
			"mgmt_cfg": "authkey=" + testAuthkey + "\ncfgversion=" + f.cfgVersion + "\nuse_aes_gcm=true",
		}))
	case 3:
		// device now uses the authkey: send system_cfg
		return int2(f.reply(f.issuedKey, map[string]any{
			"_type":      "setparam",
			"system_cfg": "mgmt.servers.0.url=http://unifi:8080/inform",
			"cfgversion": f.cfgVersion,
		}))
	default:
		// connected: noop with interval
		return int2(f.reply(f.issuedKey, map[string]any{"_type": "noop", "interval": 10}))
	}
}

// int2 adapts (int,[]byte) to the (int,[]byte,error) transport signature.
func int2(status int, body []byte) (int, []byte, error) { return status, body, nil }

func newTestAgent(tr Transport) *Agent {
	d := payload.Device{
		Model: "UMBBE630", ModelDisplay: "U5G Max", FirmwareVersion: "8.0.4.19980",
		Country: "DE", MAC: "02:00:00:00:00:01", Hostname: "g5ts",
		IP: "192.168.1.71", Netmask: "255.255.255.0", Gateway: "192.168.1.1", ReportHostNetmask: true,
	}
	a := New(d, ztesource.NewSimSource(), tr, "http://unifi:8080/inform")
	a.now = func() int64 { return 1700000000 }
	return a
}

// TestFullAdoptionHandshake exercises the whole state machine end-to-end, offline.
func TestFullAdoptionHandshake(t *testing.T) {
	fc := &fakeController{t: t, deviceMAC: "02:00:00:00:00:01"}
	a := newTestAgent(fc)

	// 1: pending
	if err := a.InformOnce(); err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusPending {
		t.Fatalf("after call 1: status %q, want pending", a.Status)
	}

	// 2: receive authkey
	if err := a.InformOnce(); err != nil {
		t.Fatal(err)
	}
	if a.State.Authkey != testAuthkey {
		t.Fatalf("authkey = %q, want %q", a.State.Authkey, testAuthkey)
	}
	if a.State.CfgVersion != "cafe0001" || !a.State.UseAESGCM {
		t.Fatalf("mgmt_cfg not applied: cfg=%q gcm=%v", a.State.CfgVersion, a.State.UseAESGCM)
	}

	// 3: receive system_cfg
	if err := a.InformOnce(); err != nil {
		t.Fatal(err)
	}
	if a.State.SystemCfg == "" {
		t.Fatal("system_cfg not stored")
	}

	// 4: connected
	if err := a.InformOnce(); err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusConnected {
		t.Fatalf("after call 4: status %q, want connected", a.Status)
	}
	if a.Interval != 10 {
		t.Errorf("interval = %d, want 10", a.Interval)
	}
}

func TestPayloadDefaultFlagFlipsAfterAdoption(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	p, _ := a.BuildPayload("http://unifi:8080/inform")
	if p["default"] != true {
		t.Error("before adoption, default must be true")
	}
	a.State.Authkey = testAuthkey
	p, _ = a.BuildPayload("http://unifi:8080/inform")
	if p["default"] != false {
		t.Error("after adoption, default must be false")
	}
}

func TestResetAfter404x3WhileAdopted(t *testing.T) {
	fc := &fakeController{t: t, deviceMAC: "02:00:00:00:00:01", forceStatus: 404}
	a := newTestAgent(fc)
	a.State.Authkey = testAuthkey
	a.State.CfgVersion = "cafe0001"
	for i := 0; i < 3; i++ {
		if err := a.InformOnce(); err != nil {
			t.Fatal(err)
		}
	}
	if a.State.Authkey != "" {
		t.Errorf("authkey should be cleared after 404 x3, got %q", a.State.Authkey)
	}
	if a.Status != StatusPending {
		t.Errorf("status = %q, want pending after reset", a.Status)
	}
}

func TestPendingOn404WhenNotAdopted(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01", forceStatus: 404})
	if err := a.InformOnce(); err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusPending {
		t.Errorf("status = %q, want pending", a.Status)
	}
	if a.State.Authkey != "" {
		t.Error("must not invent an authkey on 404")
	}
}

func TestSetAdoptCmdStoresKey(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	a.handleResponse(map[string]any{"_type": "cmd", "cmd": "set-adopt", "key": "ABCDEF0123456789ABCDEF0123456789"})
	if a.State.Authkey != "abcdef0123456789abcdef0123456789" {
		t.Errorf("authkey = %q, want lowercased stored key", a.State.Authkey)
	}
	if a.Status != StatusAdopting {
		t.Errorf("status = %q, want adopting", a.Status)
	}
}

func TestSetAdoptCmdRejectsBadKey(t *testing.T) {
	a := newTestAgent(&fakeController{t: t, deviceMAC: "02:00:00:00:00:01"})
	a.handleResponse(map[string]any{"_type": "cmd", "cmd": "set-adopt", "key": "tooshort"})
	if a.State.Authkey != "" {
		t.Error("must reject an authkey that is not 32 hex chars")
	}
}
