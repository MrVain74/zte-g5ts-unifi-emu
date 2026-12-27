package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"g5ts-agent/internal/agent"
	"g5ts-agent/internal/mapper"
	"g5ts-agent/internal/payload"
)

func sampleAgent() *agent.Agent {
	a := &agent.Agent{}
	a.Status = agent.StatusConnected
	a.State.CfgVersion = "42"
	a.LastRaw = mapper.Raw{
		Net:     map[string]string{"network_type": "NR5G_NSA", "nr5g_action_band": "n78", "nr5g_rsrp": "-95", "nr5g_snr": "18"},
		Sim:     map[string]string{"sim_iccid": "8949012345678901234", "sim_states": "ready", "sim_imsi": "262010000000000", "msisdn": "491700000000", "wlan_mac_address": "aa:bb:cc:00:11:22"},
		Device:  map[string]string{"imei": "356789012345678", "device_uptime": "1234", "mac": "aa:bb:cc:dd:ee:ff", "sn": "SN-TESTONLY"},
		Traffic: map[string]string{"connect_status": "ppp_connected", "ubus_rpc_session": "TESTONLY-not-a-real-token", "station_list": "aa:bb:cc:00:11:22;dd:ee:ff:00:11:22"},
		IP:      map[string]string{"ipv4_address": "10.20.30.40"},
	}
	return a
}

func TestMaskGroupKeysValuesAndNoOverMasking(t *testing.T) {
	in := map[string]string{
		"sim_iccid": "8949012345678901234", "sim_states": "ready",
		"msisdn": "491700000000", "mac": "aa:bb:cc:dd:ee:ff", "sn": "SN-X",
		"wlan_mac_address": "aa:bb:cc:00:11:22", "bssid": "aa:bb:cc:00:11:33",
		"station_list": "aa:bb:cc:00:11:22;dd:ee:ff:00:11:22",
		"nr5g_snr":     "18", "web_password": "TESTONLY", "ubus_rpc_session": "TESTONLY",
	}
	out := maskGroup(in, true)
	for _, k := range []string{"sim_iccid", "msisdn", "mac", "sn", "wlan_mac_address", "bssid"} {
		if out[k] != "<redacted>" {
			t.Fatalf("identifier key %q not masked: %q", k, out[k])
		}
	}
	for _, k := range []string{"web_password", "ubus_rpc_session"} {
		if out[k] != "<secret>" {
			t.Fatalf("secret %q not masked: %q", k, out[k])
		}
	}
	// value-based MAC masking under a neutral key: no MAC-shaped substring may survive.
	if strings.Count(out["station_list"], ":") != 0 {
		t.Fatalf("MAC value under neutral key not masked: %q", out["station_list"])
	}
	// must NOT over-mask: nr5g_snr contains "sn" but is not an identifier.
	if out["nr5g_snr"] != "18" {
		t.Fatalf("nr5g_snr was wrongly masked: %q", out["nr5g_snr"])
	}
	// secrets stay masked even with ids NOT masked; non-identifiers kept.
	clear := maskGroup(in, false)
	if clear["sim_iccid"] != "8949012345678901234" || clear["nr5g_snr"] != "18" {
		t.Fatalf("mask off should keep ids/values: %+v", clear)
	}
	if clear["web_password"] != "<secret>" || clear["ubus_rpc_session"] != "<secret>" {
		t.Fatalf("secrets must stay masked regardless of -status-include-ids: %+v", clear)
	}
	if in["sim_iccid"] != "8949012345678901234" {
		t.Fatalf("source map was mutated")
	}
}

func TestBuildStatusSnapshotMaskedWithCacheAge(t *testing.T) {
	snap := buildStatusSnapshot(sampleAgent(), "ubus:https://192.168.50.2", true, 1700, 42, true)
	if snap.Time != 1700 || snap.AdoptionStatus != "connected" || snap.CfgVersion != "42" {
		t.Fatalf("meta wrong: %+v", snap)
	}
	if !snap.IdentifiersMasked {
		t.Fatal("identifiers_masked should be true")
	}
	if !snap.CacheAgeKnown || snap.CacheAgeSeconds == nil || *snap.CacheAgeSeconds != 42 {
		t.Fatalf("cache age not reported: known=%v sec=%v", snap.CacheAgeKnown, snap.CacheAgeSeconds)
	}
	if snap.Freshness["net"] != "live" || snap.Freshness["device"] != "cache" {
		t.Fatalf("freshness map wrong: %+v", snap.Freshness)
	}
	if snap.Raw["device"]["imei"] != "<redacted>" || snap.Raw["sim"]["sim_iccid"] != "<redacted>" ||
		snap.Raw["sim"]["sim_imsi"] != "<redacted>" || snap.Raw["sim"]["msisdn"] != "<redacted>" ||
		snap.Raw["device"]["mac"] != "<redacted>" || snap.Raw["device"]["sn"] != "<redacted>" ||
		snap.Raw["sim"]["wlan_mac_address"] != "<redacted>" {
		t.Fatalf("identifiers not masked: %+v", snap.Raw)
	}
	if strings.Count(snap.Raw["traffic"]["station_list"], ":") != 0 {
		t.Fatalf("MAC list not value-masked: %q", snap.Raw["traffic"]["station_list"])
	}
	if snap.Raw["traffic"]["ubus_rpc_session"] != "<secret>" {
		t.Fatalf("session token not masked")
	}
	if snap.Raw["net"]["nr5g_action_band"] != "n78" || snap.Raw["net"]["nr5g_rsrp"] != "-95" || snap.Raw["net"]["nr5g_snr"] != "18" {
		t.Fatalf("signal/band lost or over-masked: %+v", snap.Raw["net"])
	}
}

func TestBuildStatusSnapshotIncludeIDsButSecretsStayMasked(t *testing.T) {
	snap := buildStatusSnapshot(sampleAgent(), "sim", false, 1, 0, false)
	if snap.IdentifiersMasked {
		t.Fatal("identifiers_masked should be false")
	}
	if snap.CacheAgeKnown || snap.CacheAgeSeconds != nil {
		t.Fatal("cache age must be omitted when unknown")
	}
	if snap.Raw["device"]["imei"] != "356789012345678" || snap.Raw["device"]["mac"] != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("ids should be present when included: %+v", snap.Raw["device"])
	}
	if snap.Raw["traffic"]["ubus_rpc_session"] != "<secret>" {
		t.Fatalf("session token must stay masked even with ids included")
	}
}

type failingSource struct{}

func (failingSource) Fetch() (mapper.Raw, error) { return mapper.Raw{}, errors.New("boom") }
func (failingSource) Name() string               { return "fail" }

func TestFailedFetchLeavesNoStaleData(t *testing.T) {
	a := agent.New(payload.Device{MAC: "02:00:00:00:00:01"}, failingSource{}, nil, "http://unused")
	if _, err := a.BuildPayload("http://unused"); err == nil {
		t.Fatal("BuildPayload should fail when Fetch fails")
	}
	snap := buildStatusSnapshot(a, "fail", true, 100, 0, false)
	for _, g := range []string{"net", "sim", "device", "traffic", "ip"} {
		if len(snap.Raw[g]) != 0 {
			t.Fatalf("group %q should be empty after failed fetch: %+v", g, snap.Raw[g])
		}
	}
}

func TestWriteStatusFileAtomicAndValid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.json")
	snap := buildStatusSnapshot(sampleAgent(), "sim", true, 99, 5, true)
	if err := writeStatusFile(path, snap); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind")
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var back statusSnapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if back.Raw["device"]["imei"] != "<redacted>" || back.Raw["net"]["network_type"] != "NR5G_NSA" {
		t.Fatalf("round-trip mismatch: %+v", back.Raw)
	}
	if back.CacheAgeSeconds == nil || *back.CacheAgeSeconds != 5 {
		t.Fatalf("cache age lost in round-trip")
	}
	// final guard: no MAC-shaped value anywhere in the serialized file (MAC regex does not
	// match IPv4, so this is safe against the ip group).
	if macValueRE.MatchString(string(b)) {
		t.Fatalf("a MAC-shaped value survived into the status file")
	}
}
