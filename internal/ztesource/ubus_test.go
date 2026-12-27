package ztesource

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"g5ts-agent/internal/mapper"
)

// fakeG5TS is an httptest server speaking the ubus JSON-RPC the real device uses, so the
// login + read + flatten path is exercised without a device.
func fakeG5TS(t *testing.T, password string) *httptest.Server {
	t.Helper()
	const sault = "abcdef0123456789"
	wantHash := g5tsPasswordHash(password, sault)

	reply := func(w http.ResponseWriter, id int, data any) {
		out := []map[string]any{{"jsonrpc": "2.0", "id": id, "result": []any{0, data}}}
		_ = json.NewEncoder(w).Encode(out)
	}

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqs []struct {
			ID     int               `json:"id"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqs); err != nil || len(reqs) == 0 {
			http.Error(w, "bad request", 400)
			return
		}
		var module, method string
		_ = json.Unmarshal(reqs[0].Params[1], &module)
		_ = json.Unmarshal(reqs[0].Params[2], &method)
		id := reqs[0].ID

		switch {
		case module == "zwrt_web" && method == "web_login_info":
			reply(w, id, map[string]any{"zte_web_sault": sault, "login_fail_num": 0})
		case module == "zwrt_web" && method == "web_login":
			var args map[string]any
			_ = json.Unmarshal(reqs[0].Params[3], &args)
			if args["password"] != wantHash {
				reply(w, id, map[string]any{"result": -1}) // wrong password
				return
			}
			reply(w, id, map[string]any{"result": 0, "ubus_rpc_session": "11112222333344445555666677778888", "timeout": 300})
		case method == "nwinfo_get_netinfo":
			reply(w, id, map[string]any{
				"network_type": "NR5G_NSA", "rmcc": "262", "rmnc": "01", "nr5g_action_band": "n78",
				"nr5g_rsrp": "-95", "nr5g_rsrq": "-11", "nr5g_rssi": "-70", "nr5g_snr": "18",
				"network_provider_fullname": "Telekom.de", "signalbar": "4",
			})
		case method == "get_sim_info":
			reply(w, id, map[string]any{
				"sim_iccid": "8949012345678901234", "current_sim_slot": "1",
				"mdm_mcc": "262", "mdm_mnc": "01", "spn_name_data": "Telekom",
				"sim_states": "ready", "modem_main_state": "complete",
			})
		case method == "get_device_info":
			reply(w, id, map[string]any{"imei": "356789012345678"})
		case method == "router_get_status":
			reply(w, id, map[string]any{
				"connect_status": "ppp_connected",
				"ipv4_address":   "10.20.30.40", "ipv4_netmask": "255.255.255.240", "mtu": "1428",
			})
		case method == "get_wwandst":
			reply(w, id, map[string]any{"month_rx_bytes": "123456", "month_tx_bytes": "6543"})
		default:
			reply(w, id, map[string]any{})
		}
	}))
}

func TestUbusLoginAndFetch(t *testing.T) {
	srv := fakeG5TS(t, "testpw")
	defer srv.Close()

	u := NewUbusSource(srv.URL, "testpw")
	raw, err := u.Fetch()
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if u.session != "11112222333344445555666677778888" {
		t.Errorf("session not established: %q", u.session)
	}
	mbb := mapper.BuildMBB(raw)
	if mbb["state"] != "ready" {
		t.Errorf("state = %v, want ready", mbb["state"])
	}
	radio := mbb["radio"].(map[string]any)
	if radio["rat"] != "5G" || radio["networkoperator"] != "Telekom.de" || radio["mcc_cc2"] != "DE" {
		t.Errorf("radio wrong: %v", radio)
	}
	ipset, ok := mbb["ip_settings"].(map[string]any)
	if !ok || ipset["ipv4_address"] != "10.20.30.40" {
		t.Errorf("ip_settings wrong: %v", mbb["ip_settings"])
	}
	sims := mbb["sim"].([]map[string]any)
	if sims[0]["iccid"] != "8949012345678901234" {
		t.Errorf("sim iccid wrong: %v", sims[0])
	}
}

func TestUbusWrongPassword(t *testing.T) {
	srv := fakeG5TS(t, "correct")
	defer srv.Close()
	u := NewUbusSource(srv.URL, "wrong")
	if _, err := u.Fetch(); err == nil {
		t.Error("Fetch with wrong password should fail (no ubus_rpc_session)")
	}
}

func TestG5tsPasswordHashShape(t *testing.T) {
	// deterministic + uppercase hex, 64 chars
	h := g5tsPasswordHash("pw", "salt")
	if len(h) != 64 {
		t.Fatalf("hash length %d, want 64", len(h))
	}
	for _, c := range h {
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'F')) {
			t.Fatalf("hash not uppercase hex: %q", h)
		}
	}
}
