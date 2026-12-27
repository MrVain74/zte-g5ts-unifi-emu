package ztesource

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"g5ts-agent/internal/mapper"
)

// oneSession behaves like the real G5TS: one web session at a time, a new login replaces the
// old one, and only a few reads work without login.
type oneSession struct {
	session string
	logins  int
	sim     string
	badPW   bool
}

func (o *oneSession) login() { o.logins++; o.session = fmt.Sprintf("%032d", o.logins) }

func (o *oneSession) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req []struct{ Params []any }
	_ = json.NewDecoder(r.Body).Decode(&req)
	sess, method := req[0].Params[0].(string), req[0].Params[2].(string)
	data := map[string]string{
		"web_login_info":            `{"zte_web_sault":"AB"}`,
		"nwinfo_get_netinfo":        `{"network_type":"ENDC","signalbar":"4","nr5g_action_band":"n1"}`,
		"get_sim_info_before":       `{"sim_states":"` + o.sim + `"}`,
		"router_get_status_no_auth": `{"current_wan_status":"ipv6_connected","opms_wan_mode":"PPP"}`,
	}[method]
	if method == "web_login" {
		if o.badPW {
			o.logins++
			data = `{"result":1}`
		} else {
			o.login()
			data = `{"result":0,"ubus_rpc_session":"` + o.session + `"}`
		}
	}
	if data == "" {
		if sess != o.session {
			_, _ = w.Write([]byte(`[{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Access denied"}}]`))
			return
		}
		data = map[string]string{"get_sim_info": `{"sim_iccid":"8949","sim_states":"sim ready"}`,
			"get_device_info": `{"device_uptime":"100"}`}[method]
		if data == "" {
			data = "{}"
		}
	}
	_, _ = w.Write([]byte(`[{"jsonrpc":"2.0","id":1,"result":[0,` + data + `]}]`))
}

func TestAgentDoesNotThrowOutTheUser(t *testing.T) {
	dev := &oneSession{sim: "sim ready"}
	srv := httptest.NewServer(dev)
	defer srv.Close()
	clock := time.Unix(1_800_000_000, 0)
	u := NewUbusSource(srv.URL, "x")
	u.now = func() time.Time { return clock }
	u.PauseFile = filepath.Join(t.TempDir(), "pause")
	run := func(d time.Duration) mapper.Raw { // informs every 10 s
		t.Helper()
		var raw mapper.Raw
		for end := clock.Add(d); clock.Before(end); clock = clock.Add(10 * time.Second) {
			var err error
			if raw, err = u.Fetch(); err != nil {
				t.Fatal(err)
			}
		}
		return raw
	}
	run(20 * time.Minute)
	if dev.logins != 1 {
		t.Fatalf("%d logins, the session must be reused", dev.logins)
	}

	dev.login() // the user logs in
	user := dev.session
	raw := run(29 * time.Minute)
	if dev.session != user {
		t.Fatal("agent threw out the user")
	}
	if raw.Net["network_type"] != "ENDC" || raw.Sim["sim_iccid"] != "8949" || raw.Traffic["connect_status"] != "ipv6_connected" {
		t.Errorf("values missing while the user is logged in: %+v", raw)
	}
	if up, _ := strconv.Atoi(raw.Device["device_uptime"]); up < 29*60 {
		t.Errorf("uptime %d does not advance", up)
	}
	run(3 * time.Minute)
	if dev.session == user {
		t.Error("agent never logs in again")
	}

	// pause: no login, however long it takes
	if err := os.WriteFile(u.PauseFile, []byte(fmt.Sprintf("%d\n", clock.Add(2*time.Hour).Unix())), 0o600); err != nil {
		t.Fatal(err)
	}
	dev.login()
	user = dev.session
	run(119 * time.Minute)
	if dev.session != user {
		t.Error("agent logged in during the pause")
	}
	run(2 * time.Minute)
	if dev.session == user {
		t.Error("agent does not resume after the pause")
	}

	dev.sim = "sim undetected"
	if raw = run(10 * time.Second); raw.Sim["sim_iccid"] != "" {
		t.Error("removed SIM still reported")
	}
}

func TestWrongPasswordIsNotRepeated(t *testing.T) {
	dev := &oneSession{badPW: true}
	srv := httptest.NewServer(dev)
	defer srv.Close()
	clock := time.Unix(1_800_000_000, 0)
	u := NewUbusSource(srv.URL, "x")
	u.now = func() time.Time { return clock }
	for i := 0; i < 100; i++ {
		if _, err := u.Fetch(); err == nil {
			t.Fatal("want an error without a complete read")
		}
		clock = clock.Add(10 * time.Second)
	}
	if dev.logins != 1 {
		t.Errorf("%d login attempts in 17 minutes, want 1", dev.logins)
	}
}

func TestNoLoginRightAfterInterruption(t *testing.T) {
	dev := &oneSession{sim: "sim ready"}
	srv := httptest.NewServer(dev)
	defer srv.Close()
	clock := time.Unix(1_800_000_000, 0)
	u := NewUbusSource(srv.URL, "x")
	u.now = func() time.Time { return clock }
	if _, err := u.Fetch(); err != nil {
		t.Fatal(err)
	}
	good := u.BaseURL
	u.BaseURL = "http://127.0.0.1:1" // device restarts
	if _, err := u.Fetch(); err == nil {
		t.Fatal("want an error while unreachable")
	}
	u.BaseURL, dev.session = good, "" // back, sessions are gone
	clock = clock.Add(2 * time.Minute)
	if raw, err := u.Fetch(); err != nil || dev.logins != 1 || raw.Net["network_type"] != "ENDC" {
		t.Errorf("logins = %d, err = %v", dev.logins, err)
	}
	clock = clock.Add(31 * time.Minute)
	if _, err := u.Fetch(); err != nil || dev.logins != 2 {
		t.Errorf("logins = %d, err = %v", dev.logins, err)
	}
}
