// Package ztesource abstracts where the raw ZTE G5TS fields come from.
//
// On the real device the agent will read zwrt_router (ubus, localhost) or goform; that
// backend needs a live device and is added in a later phase (see UbusSource stub). For
// local development and tests we use SimSource (deterministic, simulated values) and
// FixtureSource (loads a JSON file of the five field groups).
//
// Every backend returns a mapper.Raw; the mapping to the UniFi mbb block lives in package
// mapper and is backend-independent.
package ztesource

import (
	"encoding/json"
	"os"

	"g5ts-agent/internal/mapper"
)

// Source yields the current raw ZTE fields. Implementations must be safe for the agent's
// single-goroutine polling loop.
type Source interface {
	Fetch() (mapper.Raw, error)
	Name() string
}

// SimSource returns a fixed, plausible 5G-NSA scenario (Telekom.de, n78, connected). It
// lets the whole agent + adoption path be exercised with no device and no network to the
// G5TS. Fields may be overridden after construction for scenario tests.
type SimSource struct {
	Raw mapper.Raw
}

// NewSimSource builds the default simulated scenario.
func NewSimSource() *SimSource {
	return &SimSource{Raw: mapper.Raw{
		Net: map[string]string{
			"network_type": "NR5G_NSA", "rmcc": "262", "rmnc": "01", "nr5g_action_band": "n78",
			"nr5g_rsrp": "-95", "nr5g_rsrq": "-11", "nr5g_rssi": "-70", "nr5g_snr": "18",
			"network_provider_fullname": "Telekom.de", "signalbar": "4",
		},
		Sim: map[string]string{
			"sim_iccid": "8949012345678901234", "current_sim_slot": "1", "mdm_mcc": "262", "mdm_mnc": "01",
			"spn_name_data": "Telekom", "sim_states": "ready", "modem_main_state": "complete",
		},
		Device:  map[string]string{"imei": "356789012345678"},
		Traffic: map[string]string{"connect_status": "ppp_connected", "month_rx_bytes": "123456", "month_tx_bytes": "6543"},
		IP:      map[string]string{"ipv4_address": "10.20.30.40", "ipv4_netmask": "255.255.255.240", "mtu": "1428"},
	}}
}

func (s *SimSource) Fetch() (mapper.Raw, error) { return s.Raw, nil }
func (s *SimSource) Name() string               { return "sim" }

// fixtureFile is the on-disk JSON shape for FixtureSource.
type fixtureFile struct {
	Net     map[string]string `json:"net"`
	Sim     map[string]string `json:"sim"`
	Device  map[string]string `json:"device"`
	Traffic map[string]string `json:"traffic"`
	IP      map[string]string `json:"ip"`
}

// FixtureSource loads the five field groups from a JSON file (for replaying captured
// device data without a device).
type FixtureSource struct {
	raw  mapper.Raw
	path string
}

func NewFixtureSource(path string) (*FixtureSource, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f fixtureFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return &FixtureSource{path: path, raw: mapper.Raw{
		Net: f.Net, Sim: f.Sim, Device: f.Device, Traffic: f.Traffic, IP: f.IP,
	}}, nil
}

func (f *FixtureSource) Fetch() (mapper.Raw, error) { return f.raw, nil }
func (f *FixtureSource) Name() string               { return "fixture:" + f.path }

// The real on-device backend (UbusSource) lives in ubus.go: it logs into the G5TS and reads
// zwrt_router / nwinfo / sim / data over the ubus JSON-RPC endpoint.
