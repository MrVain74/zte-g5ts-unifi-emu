// Package mapper maps the real ZTE G5TS fields (zwrt_router / goform, names from
// zte-cpe-rs src/g5ts/api/*) onto the UniFi `mbb` block that UniFi Network expects in
// the inform. A faithful port of ~/zte-bridge/g5ts_bridge/mapper.py.
//
// Mandatory strings in the controller parser (else a NullPointerException "mccCc2" stalls
// provisioning site-wide): rat, band, networkoperator, mcc_cc2.
//
// ZTE values arrive as strings (goform/ubus), so every group is a map[string]string. The
// mbb block is a map[string]any so missing/optional fields are simply absent, matching the
// Python dict-comprehension that drops None values.
package mapper

import (
	"math"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf16"
)

var requiredRadioStr = []string{"rat", "band", "networkoperator", "mcc_cc2"}

// mccCC2 maps a Mobile Country Code to an ISO-3166-1 alpha-2 code (excerpt, extensible).
var mccCC2 = map[int]string{
	262: "DE", 232: "AT", 228: "CH", 234: "GB", 208: "FR", 222: "IT",
	214: "ES", 204: "NL", 270: "LU", 206: "BE", 310: "US",
}

// Raw groups the five ZTE field groups the mapper consumes.
type Raw struct {
	Net     map[string]string // network/signal (zwrt_router router_get_status etc.)
	Sim     map[string]string
	Device  map[string]string
	Traffic map[string]string
	IP      map[string]string
}

// Group returns the named field map ("net"/"sim"/"device"/"traffic"/"ip"); unknown names
// return the Net map. Used by data backends to route flattened fields into the right group.
func (r Raw) Group(name string) map[string]string {
	switch name {
	case "sim":
		return r.Sim
	case "device":
		return r.Device
	case "traffic":
		return r.Traffic
	case "ip":
		return r.IP
	default:
		return r.Net
	}
}

func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	s = strings.TrimSpace(s)
	n, err := strconv.Atoi(s)
	if err != nil {
		// Signal values may arrive as decimals ("-95.0"); byte counters are plain integers.
		f, ferr := strconv.ParseFloat(s, 64)
		if ferr != nil || math.IsNaN(f) || math.Abs(f) > 1e15 {
			return 0, false
		}
		return int(math.Round(f)), true
	}
	return n, true
}

// first returns the first non-empty value from m for the given keys.
func first(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := m[k]; v != "" {
			return v
		}
	}
	return ""
}

// firstInt returns the first parseable int from m for the given keys.
func firstInt(m map[string]string, keys ...string) (int, bool) {
	for _, k := range keys {
		if n, ok := atoi(m[k]); ok {
			return n, true
		}
	}
	return 0, false
}

// rat maps ZTE network_type to (label, is5g), matching _rat() in mapper.py.
func rat(networkType string) (string, bool) {
	nt := strings.ToUpper(strings.TrimSpace(networkType))
	switch {
	// Real G5TS values (web UI type_4g/type_5g/type_5g_sa, strings of zte_topsw_nwinfo).
	case strings.Contains(nt, "NO_SERVICE") || strings.Contains(nt, "NO SERVICE") ||
		strings.Contains(nt, "LIMITED_SERVICE") || strings.Contains(nt, "LIMITED SERVICE"):
		return "", false
	case nt == "ENDC" || nt == "EN-DC":
		return "5G-NSA", true
	case nt == "SA" || nt == "NR5G-SA":
		return "5G-SA", true
	case strings.Contains(nt, "NR5G_SA") || strings.Contains(nt, "NR_SA"):
		return "5G-SA", true
	case strings.Contains(nt, "NR5G") || strings.Contains(nt, "5G"):
		return "5G-NSA", true
	case strings.Contains(nt, "LTE") || strings.Contains(nt, "4G"):
		return "LTE", false
	case strings.Contains(nt, "WCDMA") || strings.Contains(nt, "3G") || strings.Contains(nt, "HSPA") || nt == "UMTS":
		return "3G", false
	case nt != "":
		return nt, false
	default:
		return "", false
	}
}

func barsToPercent(bars string) int {
	b, ok := atoi(bars)
	if !ok {
		return 0
	}
	p := int(math.Round(float64(b) / 5.0 * 100))
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

// Connected reports whether a ZTE connect_status means an established data call. Real values
// (zte_topsw_data): ipv4_connected, ipv6_connected, ipv4_ipv6_connected, disconnected,
// connecting, disconnecting. "connecting" must NOT count as connected.
func Connected(status string) bool {
	cs := strings.ToLower(strings.TrimSpace(status))
	return cs == "connected" || strings.HasSuffix(cs, "_connected")
}

func connected(traffic map[string]string) bool {
	return Connected(first(traffic, "connect_status", "ppp_status"))
}

// bandLabel shortens the firmware's "LTE BAND 3" to "B3"; other values pass through.
func bandLabel(b string) string {
	up := strings.ToUpper(strings.TrimSpace(b))
	if n := strings.TrimPrefix(up, "LTE BAND "); n != up {
		return "B" + strings.TrimSpace(n)
	}
	return b
}

// decodeSPN decodes the firmware's hex UTF-16BE provider name ("0054..."); anything that is
// not such a string is returned unchanged.
func decodeSPN(s string) string {
	if len(s) < 4 || len(s)%4 != 0 {
		return s
	}
	var u []uint16
	for i := 0; i < len(s); i += 4 {
		v, err := strconv.ParseUint(s[i:i+4], 16, 16)
		if err != nil {
			return s
		}
		if v != 0 {
			u = append(u, uint16(v))
		}
	}
	return string(utf16.Decode(u))
}

func validIMEI(s string) bool {
	if len(s) != 15 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// signalBars returns the ZTE bar count as the 0-5 value UniFi expects.
func signalBars(bars string) int {
	b, _ := atoi(bars)
	return min(max(b, 0), 5)
}

// MapRadio maps the radio status. It started as a port of map_radio(); field names and values
// follow what a real U5G Max shows in the controller (github.com/unpoller/unifi,
// endpoints_data/stat-device-umbb.json): rat is just "5G", signal is 0-5 bars, and on 5G the
// plain and the _nr signal values carry the same reading. That sample is 5G SA; using "5G" for
// NSA as well is an assumption.
func MapRadio(net map[string]string) map[string]any {
	ratLabel, is5g := rat(net["network_type"])
	mcc, mccOK := atoi(net["rmcc"])
	mnc, mncOK := atoi(net["rmnc"])

	var band string
	var rsrp, rsrq int
	var rsrpOK, rsrqOK bool
	var sinr string
	var pci, channel int
	var pciOK, channelOK bool
	if is5g {
		band = first(net, "nr5g_action_band", "wan_active_band")
		rsrp, rsrpOK = firstInt(net, "nr5g_rsrp", "Z5g_rsrp")
		rsrq, rsrqOK = firstInt(net, "nr5g_rsrq", "Z5g_rsrq")
		sinr = first(net, "nr5g_snr", "Z5g_snr", "Z5g_SINR")
		pci, pciOK = atoi(net["nr5g_pci"])
		channel, channelOK = atoi(net["nr5g_action_channel"])
	} else {
		band = net["wan_active_band"]
		rsrp, rsrpOK = atoi(net["lte_rsrp"])
		rsrq, rsrqOK = atoi(net["lte_rsrq"])
		sinr = net["lte_snr"]
		pci, pciOK = atoi(net["lte_pci"])
		channel, channelOK = atoi(net["wan_active_channel"])
	}
	operator := first(net, "network_provider_fullname", "network_provider")
	bars := net["signalbar"]
	cellID, cellIDOK := atoi(net["cell_id"])
	roam := net["simcard_roam"]
	if ratLabel == "" {
		// Not registered (no or limited service): the modem still measures some cell nearby,
		// but that is not the signal of a connection.
		band, sinr, bars, roam = "", "", "", ""
		rsrpOK, rsrqOK, pciOK, channelOK, cellIDOK = false, false, false, false, false
	}

	sa := ratLabel == "5G-SA"
	if is5g {
		ratLabel = "5G"
	}
	radio := map[string]any{
		"rat":                ratLabel,
		"5g_sa_mode":         sa,
		"band":               bandLabel(band),
		"networkoperator":    operator,
		"mcc_cc2":            mccCC2[mcc], // "" when unknown; sanitize fixes it
		"signal":             signalBars(bars),
		"signal_percent":     barsToPercent(bars),
		"mcc":                0,
		"mnc":                0,
		"registration_state": registrationState(ratLabel),
	}
	if mccOK {
		radio["mcc"] = mcc
	}
	if mncOK {
		radio["mnc"] = mnc
	}
	if rsrpOK {
		radio["rsrp"] = rsrp
		if is5g {
			radio["rsrp_nr"] = rsrp
		}
	}
	if rsrqOK {
		radio["rsrq"] = rsrq
		if is5g {
			radio["rsrq_nr"] = rsrq
		}
	}
	if sinr != "" {
		radio["sinr"] = sinr
		if f, err := strconv.ParseFloat(strings.TrimSpace(sinr), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			radio["snr"] = f
			if is5g {
				radio["snr_nr"] = f
			}
		}
	}
	if pciOK {
		radio["pci"] = pci
	}
	if channelOK {
		radio["channel"] = channel
	}
	if cellIDOK {
		radio["cell_id"] = cellID
	}
	if roam != "" {
		radio["roaming"] = !strings.EqualFold(strings.TrimSpace(roam), "home")
	}
	return radio
}

// registrationState reports the real U5G Max's coarse network-registration code: 1 when the
// modem has a RAT label (registered to a cell), 0 otherwise (searching/no service).
func registrationState(ratLabel string) int {
	if ratLabel == "" {
		return 0
	}
	return 1
}

// MapState ports map_state().
func MapState(sim, traffic map[string]string) string {
	if connected(traffic) {
		return "ready"
	}
	ms := strings.ToLower(sim["modem_main_state"])
	ss := strings.ToLower(sim["sim_states"])
	simReady := strings.Contains(ss, "ready") && !strings.Contains(ss, "not ready")
	if simReady || strings.Contains(ms, "complete") {
		return "searching"
	}
	if strings.Contains(ms, "sim_undetected") || strings.Contains(ss, "absent") || strings.Contains(ss, "no_sim") {
		return "sim_activation"
	}
	return "modem_init"
}

// MapSim ports map_sim() (single-slot, matching the reference).
func MapSim(sim, traffic map[string]string, active bool) []map[string]any {
	present := sim["sim_iccid"] != ""
	slot, ok := atoi(sim["current_sim_slot"])
	if !ok {
		slot = 1
	}
	mcc, _ := atoi(sim["mdm_mcc"])
	mnc, _ := atoi(sim["mdm_mnc"])
	rx, _ := firstInt(traffic, "month_rx_bytes", "monthly_rx_bytes", "flux_monthly_rx_bytes")
	tx, _ := firstInt(traffic, "month_tx_bytes", "monthly_tx_bytes", "flux_monthly_tx_bytes")
	return []map[string]any{{
		"slot":         slot,
		"card_present": present,
		"active":       active && present,
		"iccid":        sim["sim_iccid"],
		"mcc":          mcc,
		"mnc":          mnc,
		"spn":          decodeSPN(sim["spn_name_data"]),
		"rxbytes":      rx,
		"txbytes":      tx,
	}}
}

// MapIP ports map_ip(); returns nil when no WAN address is present.
func MapIP(ip map[string]string) map[string]any {
	addr := first(ip, "ipv4_address", "wan_ipaddr")
	if addr == "" {
		return nil
	}
	netmask := first(ip, "ipv4_netmask", "wan_netmask")
	if netmask == "" {
		netmask = "255.255.255.0"
	}
	mtu, ok := atoi(ip["mtu"])
	if !ok {
		mtu = 1500
	}
	return map[string]any{"ipv4_address": addr, "ipv4_netmask": netmask, "mtu": mtu}
}

// ip6 returns s as address, with /64 appended when prefixed is set (a mobile network assigns a
// /64; the firmware reports the bare address). Invalid values become "".
func ip6(s string, prefixed bool) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "/")
	a, err := netip.ParseAddr(s)
	if err != nil || !a.Is6() || a.Is4In6() || a.IsUnspecified() {
		return ""
	}
	if prefixed {
		return a.String() + "/64"
	}
	return a.String()
}

// MapIPv6 returns the cellular IPv6 settings as the U5G Max reports them, nil without address.
func MapIPv6(ip map[string]string) map[string]any {
	addr := ip6(ip["ipv6_address"], true)
	if addr == "" {
		return nil
	}
	mtu, ok := atoi(ip["mtu"])
	if !ok {
		mtu = 1500
	}
	out := map[string]any{"ipv6_address": addr, "mtu": mtu}
	for k, v := range map[string]string{
		"ipv6_gateway": ip6(ip["ipv6_gateway"], true),
		"ipv6_dns":     ip6(ip["ipv6_dns_prefer"], false),
		"ipv6_dns2":    ip6(ip["ipv6_dns_standby"], false),
	} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// BuildMBB ports build_mbb(): assembles and sanitizes the mbb block.
func BuildMBB(r Raw) map[string]any {
	conn := connected(r.Traffic)
	state := MapState(r.Sim, r.Traffic)
	imei := r.Device["imei"]
	if !validIMEI(imei) { // never substitute the IMSI: the web API returns it encrypted
		imei = ""
	}
	slot, ok := atoi(r.Sim["current_sim_slot"])
	if !ok {
		slot = 1
	}
	radio := MapRadio(r.Net)
	radio["current_slot"] = slot
	block := map[string]any{
		"mode":         "failover",
		"state":        state,
		"imei":         imei,
		"primary_slot": slot,
		"has_coverage": conn || state == "ready",
		"radio":        radio,
		"sim":          MapSim(r.Sim, r.Traffic, conn),
	}
	radio["has_coverage"] = block["has_coverage"]
	if ipset := MapIP(r.IP); ipset != nil {
		block["ip_settings"] = ipset
	}
	if v6 := MapIPv6(r.IP); v6 != nil && conn {
		block["ipv6_settings"] = v6
	}
	return SanitizeMBB(block)
}

// SanitizeMBB ports sanitize_mbb(): enforces the mandatory radio strings and a non-empty
// mcc_cc2 (falls back to "DE" like the bridge reference).
func SanitizeMBB(block map[string]any) map[string]any {
	if s, ok := block["state"].(string); !ok || s == "" {
		block["state"] = "modem_init"
	}
	radio, ok := block["radio"].(map[string]any)
	if !ok {
		radio = map[string]any{}
		block["radio"] = radio
	}
	for _, k := range requiredRadioStr {
		if _, isStr := radio[k].(string); !isStr {
			if k == "mcc_cc2" {
				radio[k] = "US"
			} else {
				radio[k] = ""
			}
		}
	}
	if radio["mcc_cc2"] == "" {
		radio["mcc_cc2"] = "DE"
	}
	return block
}
