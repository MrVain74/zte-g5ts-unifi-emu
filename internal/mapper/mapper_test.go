package mapper

import (
	"encoding/json"
	"testing"
)

// pyReferenceMBB is the exact output of the proven Python bridge build_mbb() on the dev host for
// pyReferenceInput below (json.dumps sort_keys=True, compact), except for the radio fields that
// were aligned with a real U5G Max on 2026-12-24 (see MapRadio), and the additional
// current_slot/has_coverage/registration_state radio fields added 2026-12-26 to cover more of
// the real device's stat/device payload (see MapRadio, BuildMBB). Go's encoding/json marshals
// map[string]any with sorted keys and no spaces, so the bytes must match exactly.
const pyReferenceMBB = `{"has_coverage":true,"imei":"356789012345678","ip_settings":{"ipv4_address":"10.20.30.40","ipv4_netmask":"255.255.255.240","mtu":1428},"mode":"failover","primary_slot":1,"radio":{"5g_sa_mode":false,"band":"n78","current_slot":1,"has_coverage":true,"mcc":262,"mcc_cc2":"DE","mnc":1,"networkoperator":"Telekom.de","rat":"5G","registration_state":1,"rsrp":-95,"rsrp_nr":-95,"rsrq":-11,"rsrq_nr":-11,"signal":4,"signal_percent":80,"sinr":"18","snr":18,"snr_nr":18},"sim":[{"active":true,"card_present":true,"iccid":"8949012345678901234","mcc":262,"mnc":1,"rxbytes":123456,"slot":1,"spn":"Telekom","txbytes":6543}],"state":"ready"}`

func pyReferenceInput() Raw {
	return Raw{
		Net: map[string]string{
			"network_type": "NR5G_NSA", "rmcc": "262", "rmnc": "01", "nr5g_action_band": "n78",
			"nr5g_rsrp": "-95", "nr5g_rsrq": "-11", "nr5g_rssi": "-70", "nr5g_snr": "18",
			"network_provider_fullname": "Telekom.de", "signalbar": "4",
		},
		Sim: map[string]string{
			"sim_iccid": "8949012345678901234", "current_sim_slot": "1", "mdm_mcc": "262", "mdm_mnc": "01",
			"spn_name_data": "Telekom", "sim_states": "ready", "modem_main_state": "complete", "sim_imsi": "262011234567890",
		},
		Device:  map[string]string{"imei": "356789012345678"},
		Traffic: map[string]string{"connect_status": "ppp_connected", "month_rx_bytes": "123456", "month_tx_bytes": "6543"},
		IP:      map[string]string{"ipv4_address": "10.20.30.40", "ipv4_netmask": "255.255.255.240", "mtu": "1428"},
	}
}

// TestBuildMBBMatchesPythonReference is the cross-implementation equivalence proof.
func TestBuildMBBMatchesPythonReference(t *testing.T) {
	got, err := json.Marshal(BuildMBB(pyReferenceInput()))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != pyReferenceMBB {
		t.Errorf("mbb mismatch:\n got %s\nwant %s", got, pyReferenceMBB)
	}
}

func TestRequiredRadioStringsNeverNull(t *testing.T) {
	// Empty input: the controller's mandatory strings must still be present as strings.
	mbb := BuildMBB(Raw{})
	radio := mbb["radio"].(map[string]any)
	for _, k := range requiredRadioStr {
		if _, ok := radio[k].(string); !ok {
			t.Errorf("radio[%q] = %v (%T), want a string", k, radio[k], radio[k])
		}
	}
	if radio["mcc_cc2"] == "" {
		t.Error("mcc_cc2 must never be empty")
	}
	if mbb["state"] != "modem_init" {
		t.Errorf("state = %v, want modem_init on empty input", mbb["state"])
	}
}

// realNetinfoNet is the real G5TS zte_nwinfo_api.nwinfo_get_netinfo fixture from the
// unifi-hotspot-gateway reference bridge (bridge/fixtures/zte_g5ts_netinfo_example.json),
// confirming cell_id/lte_pci/nr5g_pci/wan_active_channel/nr5g_action_channel/simcard_roam are
// real on-device field names, not invented ones.
var realNetinfoNet = map[string]string{
	"network_type": "NR5G_NSA", "network_provider": "Telekom.de", "network_provider_fullname": "Telekom Deutschland",
	"simcard_roam": "Home", "signalbar": "4", "rmcc": "262", "rmnc": "1",
	"wan_active_band": "B3", "wan_active_channel": "1300", "cell_id": "12345678", "lte_pci": "110", "bandwidth": "20MHz",
	"lte_rsrp": "-95", "lte_rsrq": "-11", "lte_rssi": "-70", "lte_snr": "12.5",
	"nr5g_action_band": "n78", "nr5g_action_channel": "646272", "nr5g_pci": "500", "nr5g_bandwidth": "100MHz",
	"nr5g_rsrp": "-88", "nr5g_rsrq": "-10", "nr5g_rssi": "-65", "nr5g_snr": "18.0",
}

func TestMapRadioRealNetinfoFields(t *testing.T) {
	radio := MapRadio(realNetinfoNet)

	// Network type is NR5G_NSA (is5g), so the 5G-side fields win: nr5g_pci, nr5g_action_channel.
	if radio["pci"] != 500 {
		t.Errorf("pci = %v, want 500 (nr5g_pci)", radio["pci"])
	}
	if radio["channel"] != 646272 {
		t.Errorf("channel = %v, want 646272 (nr5g_action_channel)", radio["channel"])
	}
	if radio["cell_id"] != 12345678 {
		t.Errorf("cell_id = %v, want 12345678", radio["cell_id"])
	}
	if roaming, ok := radio["roaming"].(bool); !ok || roaming {
		t.Errorf("roaming = %v, want false (simcard_roam=Home)", radio["roaming"])
	}
	if radio["registration_state"] != 1 {
		t.Errorf("registration_state = %v, want 1 (registered)", radio["registration_state"])
	}
}

func TestMapRadioRoamingTrueWhenNotHome(t *testing.T) {
	net := map[string]string{}
	for k, v := range realNetinfoNet {
		net[k] = v
	}
	net["simcard_roam"] = "International"
	radio := MapRadio(net)
	if roaming, ok := radio["roaming"].(bool); !ok || !roaming {
		t.Errorf("roaming = %v, want true (simcard_roam=International)", radio["roaming"])
	}
}

func TestMapRadioUnregisteredOmitsCellFields(t *testing.T) {
	// No service: cell_id/pci/channel/roaming must not leak a stale reading, and
	// registration_state must be 0.
	net := map[string]string{"network_type": "NO_SERVICE", "cell_id": "12345678", "lte_pci": "110"}
	radio := MapRadio(net)
	for _, k := range []string{"cell_id", "pci", "channel", "roaming"} {
		if _, present := radio[k]; present {
			t.Errorf("radio[%q] = %v, want absent when unregistered", k, radio[k])
		}
	}
	if radio["registration_state"] != 0 {
		t.Errorf("registration_state = %v, want 0 when unregistered", radio["registration_state"])
	}
}

func TestRatMapping(t *testing.T) {
	cases := map[string]struct {
		label string
		is5g  bool
	}{
		"NR5G_SA": {"5G-SA", true}, "NR5G_NSA": {"5G-NSA", true}, "LTE": {"LTE", false},
		"WCDMA": {"3G", false}, "": {"", false},
	}
	for in, want := range cases {
		gotLabel, gotIs5g := rat(in)
		if gotLabel != want.label || gotIs5g != want.is5g {
			t.Errorf("rat(%q) = (%q,%v), want (%q,%v)", in, gotLabel, gotIs5g, want.label, want.is5g)
		}
	}
}

func TestBarsToPercent(t *testing.T) {
	for in, want := range map[string]int{"0": 0, "1": 20, "4": 80, "5": 100, "": 0, "x": 0} {
		if got := barsToPercent(in); got != want {
			t.Errorf("barsToPercent(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestMapStateTransitions(t *testing.T) {
	if s := MapState(map[string]string{}, map[string]string{"connect_status": "ppp_connected"}); s != "ready" {
		t.Errorf("connected -> %q, want ready", s)
	}
	if s := MapState(map[string]string{"sim_states": "absent"}, map[string]string{}); s != "sim_activation" {
		t.Errorf("absent sim -> %q, want sim_activation", s)
	}
	if s := MapState(map[string]string{}, map[string]string{"connect_status": "disconnected"}); s != "modem_init" {
		t.Errorf("disconnected -> %q, want modem_init", s)
	}
}

// Values the G5TS firmware really uses (web UI type tables, zte_topsw_* strings).
func TestFirmwareNetworkTypes(t *testing.T) {
	for in, want := range map[string]string{
		"ENDC": "5G-NSA", "EN-DC": "5G-NSA", "SA": "5G-SA", "NR5G-SA": "5G-SA", "LTE_CA": "LTE",
		"LTE-NSA": "LTE", "HSPA+": "3G", "NO_SERVICE": "", "LIMITED_SERVICE_LTE": "",
	} {
		if got, _ := rat(in); got != want {
			t.Errorf("rat(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConnectedStates(t *testing.T) {
	for in, want := range map[string]bool{
		"ipv4_connected": true, "ipv6_connected": true, "ipv4_ipv6_connected": true, "ppp_connected": true,
		"connected": true, "connecting": false, "disconnecting": false, "disconnected": false,
		"ipv4_disconnected": false, "": false,
	} {
		if got := Connected(in); got != want {
			t.Errorf("Connected(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestFirmwareSimStates(t *testing.T) {
	for _, c := range []struct{ ms, ss, want string }{
		{"modem_init_complete", "sim ready", "searching"}, {"", "sim not ready", "modem_init"},
		{"modem_sim_undetected", "", "sim_activation"}, {"modem_waitpin", "", "modem_init"},
	} {
		if got := MapState(map[string]string{"modem_main_state": c.ms, "sim_states": c.ss}, nil); got != c.want {
			t.Errorf("%+v -> %q", c, got)
		}
	}
}

func TestSPNAndBand(t *testing.T) {
	if got := decodeSPN("004F0032"); got != "O2" {
		t.Errorf("SPN = %q", got)
	}
	if got := decodeSPN("Vodafone"); got != "Vodafone" {
		t.Errorf("SPN = %q", got)
	}
	if got := bandLabel("LTE BAND 20"); got != "B20" {
		t.Errorf("band = %q", got)
	}
}

// Real G5TS values, 2026-12-24 (addresses replaced): 5G NSA on an IPv6-only data call.
func TestRealDevice5GNSA(t *testing.T) {
	r := Raw{
		Net: map[string]string{"network_type": "ENDC", "signalbar": "3", "wan_active_band": "LTE BAND 3",
			"nr5g_action_band": "n1", "nr5g_rsrp": "-103", "nr5g_rsrq": "-11", "nr5g_snr": "12.5", "nr5g_rssi": "-93",
			"lte_rsrp": "-99", "lte_rsrq": "-7", "lte_snr": "14.0", "rmcc": "262", "rmnc": "1"},
		Traffic: map[string]string{"connect_status": "ipv6_connected"},
		IP: map[string]string{"ipv6_address": "2001:db8:322:5a9b:4eec:e525:5785:9bd4", "ipv6_gateway": "fe80::1:2:3:4",
			"ipv6_dns_prefer": "2001:db8::53", "ipv6_dns_standby": "x"},
	}
	mbb := BuildMBB(r)
	radio := mbb["radio"].(map[string]any)
	for k, want := range map[string]any{"rat": "5G", "5g_sa_mode": false, "band": "n1", "signal": 3, "signal_percent": 60,
		"rsrp": -103, "rsrp_nr": -103, "rsrq_nr": -11, "snr": 12.5, "snr_nr": 12.5} {
		if radio[k] != want {
			t.Errorf("radio[%s] = %v, want %v", k, radio[k], want)
		}
	}
	got, _ := json.Marshal(mbb["ipv6_settings"])
	want := `{"ipv6_address":"2001:db8:322:5a9b:4eec:e525:5785:9bd4/64","ipv6_dns":"2001:db8::53","ipv6_gateway":"fe80::1:2:3:4/64","mtu":1500}`
	if string(got) != want {
		t.Errorf("ipv6_settings = %s", got)
	}
	if _, ok := mbb["ip_settings"]; ok {
		t.Error("ip_settings without an IPv4 address")
	}
	r.Traffic["connect_status"] = "disconnected"
	if _, ok := BuildMBB(r)["ipv6_settings"]; ok {
		t.Error("stale IPv6 settings reported while disconnected")
	}
}

func TestRadioLTEAndSA(t *testing.T) {
	lte := MapRadio(map[string]string{"network_type": "LTE-NSA", "signalbar": "5", "wan_active_band": "LTE BAND 20",
		"lte_rsrp": "-80", "lte_snr": "14.0", "nr5g_rsrp": "-100"})
	if lte["rat"] != "LTE" || lte["signal"] != 5 || lte["rsrp"] != -80 || lte["snr"] != 14.0 {
		t.Errorf("lte: %v", lte)
	}
	if _, ok := lte["rsrp_nr"]; ok {
		t.Error("NR signal reported without active 5G")
	}
	if sa := MapRadio(map[string]string{"network_type": "SA", "signalbar": "9"}); sa["rat"] != "5G" || sa["5g_sa_mode"] != true || sa["signal"] != 5 {
		t.Errorf("sa: %v", sa)
	}
}
