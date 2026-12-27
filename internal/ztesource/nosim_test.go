package ztesource

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"g5ts-agent/internal/mapper"
)

// Replies of a real G5TS (firmware MED_DE_G5TSV1.0.0B12) without SIM, read 2026-12-24;
// identifiers replaced. The device camps on a foreign LTE cell with limited service, returns
// the IMSI encrypted, and has the IMEI only in the config, next to a non-UTF-8 value.
var noSIM = map[string]string{
	"web_login_info":     `{"zte_web_sault":"AB"}`,
	"web_login":          `{"result":0,"ubus_rpc_session":"11112222333344445555666677778888"}`,
	"nwinfo_get_netinfo": `{"network_type":"LIMITED_SERVICE_LTE","signalbar":"","wan_active_band":"LTE BAND 20","rmcc":0,"rmnc":0,"nr5g_rsrp":0,"lte_rsrp":-83,"lte_rsrq":-8,"lte_rssi":-56,"lte_snr":"11.0"}`,
	"get_sim_info":       `{"sim_states":"sim undetected","sim_iccid":"","sim_imsi":"` + strings.Repeat("Ab+/", 10) + `","modem_main_state":"modem_sim_undetected","current_sim_slot":"1"}`,
	"get_device_info":    `{"modem_imei":"","device_uptime":"3229","cpuinfo":[],"meminfo":{"total":"277780","free":"24136","avaliable":"69716"},"flashinfo":[{"size":"44540","used":"568","avail":"41664"}]}`,
	"get":                `{"values":{"digitalcode":"` + "\xff\xff" + `","modem_msn":"123","imei":"356789012345678"}}`,
}

func noSIMServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req []struct{ Params []any }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		data := noSIM[req[0].Params[2].(string)]
		if data == "" {
			data = "{}"
		}
		_, _ = w.Write([]byte(`[{"jsonrpc":"2.0","id":1,"result":[0,` + data + `]}]`))
	}))
}

func TestRealDeviceWithoutSIM(t *testing.T) {
	srv := noSIMServer(t)
	defer srv.Close()
	raw, err := NewUbusSource(srv.URL, "x").Fetch()
	if err != nil {
		t.Fatal(err)
	}
	mbb := mapper.BuildMBB(raw)
	if mbb["imei"] != "356789012345678" {
		t.Errorf("imei = %v", mbb["imei"])
	}
	radio := mbb["radio"].(map[string]any)
	for _, k := range []string{"sinr", "rsrp", "rsrq"} {
		if v, ok := radio[k]; ok {
			t.Errorf("%s = %v reported without a network", k, v)
		}
	}
	if radio["band"] != "" || radio["rat"] != "" || radio["signal"] != 0 || radio["signal_percent"] != 0 {
		t.Errorf("radio = %v", radio)
	}
	h := HostFromRaw(raw)
	if h == nil || h.UptimeSec != 3229 || h.MemTotalKB != 277780 || h.MemUsedKB != 277780-69716 {
		t.Errorf("host = %+v", h)
	}
}

func TestIMSINeverReportedAsIMEI(t *testing.T) {
	raw := newRaw()
	raw.Sim["sim_imsi"] = "262011234567890"
	if v := mapper.BuildMBB(raw)["imei"]; v != "" {
		t.Errorf("imei = %v, want empty", v)
	}
}

func TestHostFromRawWithoutUptime(t *testing.T) {
	if h := HostFromRaw(newRaw()); h != nil {
		t.Errorf("got %+v, want nil", h)
	}
}
