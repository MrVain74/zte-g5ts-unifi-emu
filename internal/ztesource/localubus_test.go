package ztesource

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"g5ts-agent/internal/mapper"
)

// fakeUbus is a stand-in for the device's `ubus` program. It is executed as a real process and
// refuses every method outside the read list, so a write call would fail the tests.
// Values follow the firmware evidence (ENDC, ipv4_ipv6_connected, "LTE BAND 3", hex SPN).
const fakeUbus = `#!/bin/sh
[ "$1 $2 $3 $4" = "-S -t 5 call" ] || { echo "bad usage: $*" >&2; exit 2; }
echo "$5 $6 $7" >> "$(dirname "$0")/calls"
[ -e "$(dirname "$0")/down" ] && { echo "Failed to connect to ubus" >&2; exit 255; }
case "$5 $6" in
"zte_nwinfo_api nwinfo_get_netinfo") echo '{"network_type":"ENDC","rmcc":262,"rmnc":1,"nr5g_action_band":"n78","wan_active_band":"LTE BAND 3","nr5g_rsrp":-95,"nr5g_rsrq":-11,"nr5g_rssi":-70,"nr5g_snr":18.5,"network_provider_fullname":"Telekom.de","signalbar":4}';;
"zwrt_zte_mdm.api get_sim_info") echo '{"modem_main_state":"modem_init_complete","sim_states":"sim ready","mdm_mcc":"262","mdm_mnc":"01","current_sim_slot":"1","spn_name_data":"00540065006C0065006B006F006D"}';;
"zwrt_mc.device.manager get_device_info") echo '{"imei":"356789012345678","device_uptime":"77"}';;
"zwrt_router.api router_get_status") echo '{"opms_wan_mode":"PPP","connect_status":"disconnected","mwan_wanlan1_status":"disconnected"}';;
"zwrt_data get_wwandst") [ "$7" = '{"cid":1,"source_module":"web","type":2}' ] || exit 2
	echo '{"cid":1,"month_tx_bytes":6543,"month_rx_bytes":20092410500}';;
"zwrt_data get_wwaniface") [ "$7" = '{"cid":1,"source_module":"web"}' ] || exit 2
	[ -e "$(dirname "$0")/nowan" ] && { echo "Command failed: Not found" >&2; exit 4; }
	[ -e "$(dirname "$0")/offline" ] && { echo '{"cid":1,"connect_status":"disconnected","ipv4_dev_name":"null","ipv4_address":"0","ipv4_gateway":"0","ipv4_netmask":"0"}'; exit 0; }
	echo '{"cid":1,"connect_status":"ipv4_ipv6_connected","ipv4_dev_name":"rmnet_data0","ipv4_address":"10.20.30.40","ipv4_gateway":"10.20.30.41","ipv4_netmask":"255.255.255.240","ipv4_dns_prefer":"10.0.0.53","ipv4_dns_standby":"10.0.0.54"}';;
*) echo "Command failed: Method not found" >&2; exit 3;;
esac
`

const fakeUci = `#!/bin/sh
[ "$1 $2" = "-q get" ] || exit 2
case "$3" in
zwrt_zte_mdm.sim_info.sim_iccid) echo 8949012345678901234;;
zwrt_data_tmp.wwaniface1.connect_status) echo ipv4_connected;;
zwrt_data_tmp.wwaniface1.ipv4_dev_name) echo rmnet_data0;;
zwrt_data_tmp.wwaniface1.ipv4_address) echo 10.9.8.7;;
zwrt_data_tmp.wwaniface1.ipv4_netmask) echo 255.255.255.252;;
zwrt_data_tmp.wwaniface1.ipv4_dns_standby) echo 0;;
*) exit 1;;
esac
`

func fakeDevice(t *testing.T) (*LocalUbusSource, string) {
	t.Helper()
	dir := t.TempDir()
	for n, c := range map[string]string{"ubus": fakeUbus, "uci": fakeUci} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	nd := filepath.Join(dir, "net", "rmnet_data0")
	if err := os.MkdirAll(nd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nd, "mtu"), []byte("1428\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &LocalUbusSource{UbusPath: filepath.Join(dir, "ubus"), UciPath: filepath.Join(dir, "uci"),
		SysNet: filepath.Join(dir, "net")}, dir
}

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLocalUbusFullStatus(t *testing.T) {
	src, dir := fakeDevice(t)
	raw, err := src.Fetch()
	if err != nil {
		t.Fatal(err)
	}
	mbb := mapper.BuildMBB(raw)
	if mbb["state"] != "ready" || mbb["imei"] != "356789012345678" {
		t.Errorf("state/imei: %v / %v", mbb["state"], mbb["imei"])
	}
	radio := mbb["radio"].(map[string]any)
	if radio["rat"] != "5G" || radio["band"] != "n78" || radio["rsrp"] != -95 || radio["sinr"] != "18.5" ||
		radio["mcc"] != 262 || radio["mcc_cc2"] != "DE" || radio["signal_percent"] != 80 {
		t.Errorf("radio: %v", radio)
	}
	sim := mbb["sim"].([]map[string]any)[0]
	if sim["iccid"] != "8949012345678901234" || sim["spn"] != "Telekom" || sim["rxbytes"] != 20092410500 || sim["active"] != true {
		t.Errorf("sim: %v", sim)
	}
	ipset := mbb["ip_settings"].(map[string]any)
	if ipset["ipv4_address"] != "10.20.30.40" || ipset["ipv4_netmask"] != "255.255.255.240" || ipset["mtu"] != 1428 {
		t.Errorf("ip_settings: %v", ipset)
	}
	want := WAN{Connected: true, Iface: "rmnet_data0", IP: "10.20.30.40", Netmask: "255.255.255.240",
		Gateway: "10.20.30.41", DNS1: "10.0.0.53", DNS2: "10.0.0.54", MTU: 1428}
	if w := WANFromRaw(raw, nil); w != want {
		t.Errorf("WAN = %+v, want %+v", w, want)
	}
	// only read methods may ever be called
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	for _, l := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if m := strings.Fields(l)[1]; !strings.Contains(m, "get_") {
			t.Errorf("non-read ubus method called: %s", l)
		}
	}
}

func TestLocalUbusDisconnectedPlaceholders(t *testing.T) {
	src, dir := fakeDevice(t)
	touch(t, filepath.Join(dir, "offline"))
	raw, err := src.Fetch()
	if err != nil {
		t.Fatal(err)
	}
	if w := WANFromRaw(raw, nil); w != (WAN{}) {
		t.Errorf("WAN must be empty when offline, got %+v", w)
	}
	mbb := mapper.BuildMBB(raw)
	if _, ok := mbb["ip_settings"]; ok {
		t.Errorf("placeholder '0' reported as address: %v", mbb["ip_settings"])
	}
	if mbb["state"] != "searching" {
		t.Errorf("state = %v, want searching", mbb["state"])
	}
}

func TestLocalUbusFallsBackToUci(t *testing.T) {
	src, dir := fakeDevice(t)
	touch(t, filepath.Join(dir, "nowan"))
	var logs []string
	src.Logf = func(f string, a ...any) { logs = append(logs, f) }
	for i := 0; i < 2; i++ {
		raw, err := src.Fetch()
		if err != nil {
			t.Fatal(err)
		}
		if w := WANFromRaw(raw, nil); !w.Connected || w.IP != "10.9.8.7" || w.DNS2 != "" {
			t.Errorf("uci fallback: %+v", w)
		}
	}
	if len(logs) != 1 {
		t.Errorf("a persistent failure must be logged once, got %d", len(logs))
	}
}

func TestLocalUbusAllDown(t *testing.T) {
	src, dir := fakeDevice(t)
	touch(t, filepath.Join(dir, "down"))
	if _, err := src.Fetch(); err == nil {
		t.Error("want an error when no endpoint answers")
	}
}

func TestLocalUbusTimeout(t *testing.T) {
	src := &LocalUbusSource{Timeout: 50 * time.Millisecond,
		Run: func(ctx context.Context, _ string, _ ...string) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }}
	if _, err := src.Fetch(); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
}

func TestWANRejectsBadValues(t *testing.T) {
	raw := newRaw()
	raw.Traffic["connect_status"] = "connecting"
	raw.IP["ipv4_address"] = "10.0.0.1"
	raw.IP["ipv4_dev_name"] = "x; reboot"
	if w := WANFromRaw(raw, nil); w.Connected || w.Iface != "" {
		t.Errorf("got %+v", w)
	}
}
