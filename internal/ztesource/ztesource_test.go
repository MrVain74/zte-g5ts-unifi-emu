package ztesource

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"g5ts-agent/internal/mapper"
)

func TestSimSourceProducesReadyMBB(t *testing.T) {
	r, err := NewSimSource().Fetch()
	if err != nil {
		t.Fatal(err)
	}
	mbb := mapper.BuildMBB(r)
	if mbb["state"] != "ready" {
		t.Errorf("sim state = %v, want ready", mbb["state"])
	}
	radio := mbb["radio"].(map[string]any)
	if radio["rat"] != "5G" || radio["mcc_cc2"] != "DE" {
		t.Errorf("unexpected radio: %v", radio)
	}
}

func TestFixtureSourceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fix.json")
	f := fixtureFile{
		Net:     map[string]string{"network_type": "LTE", "wan_active_band": "B3", "rmcc": "262", "signalbar": "3"},
		Sim:     map[string]string{"sim_iccid": "8900000000000000001", "sim_states": "ready"},
		Device:  map[string]string{"imei": "111111111111111"},
		Traffic: map[string]string{"connect_status": "ppp_connected"},
		IP:      map[string]string{"ipv4_address": "100.64.0.5"},
	}
	b, _ := json.Marshal(f)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	src, err := NewFixtureSource(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := src.Fetch()
	if err != nil {
		t.Fatal(err)
	}
	mbb := mapper.BuildMBB(r)
	if mbb["state"] != "ready" {
		t.Errorf("state = %v, want ready", mbb["state"])
	}
	radio := mbb["radio"].(map[string]any)
	if radio["rat"] != "LTE" || radio["band"] != "B3" {
		t.Errorf("unexpected radio: %v", radio)
	}
}
