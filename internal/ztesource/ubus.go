// UbusSource is the real on-device data backend: it logs into the ZTE G5TS and reads the
// mobile/WAN status over the ubus JSON-RPC endpoint, then flattens the responses into a
// mapper.Raw. Protocol taken from the reference zte-cpe-rs (src/g5ts/mod.rs):
//
//	POST <base>/ubus/?t=<unix>  body: [{"jsonrpc":"2.0","id":n,"method":"call",
//	                                   "params":[<session>,<module>,<method>,{<args>}]}]
//	resp: [{"jsonrpc":"2.0","id":n,"result":[<code>, {<data>}]}]   (code 0 = ok)
//
// Login (session "000…0", module "zwrt_web"):
//  1. web_login_info {}            -> {"zte_web_sault": "<hex>"}
//  2. web_login {"password": H}    -> {"result":0, "ubus_rpc_session":"<32hex>"}
//     with H = SHA256( SHA256(pw).UPPER + sault ).UPPER
//
// Status reads are plain JSON (no AES; AES in the firmware guards only specific fields like
// sim_imsi and the legacy goform path). Field names the mapper consumes are resolved live;
// here every returned leaf is passed through as a string so the mapper can pick what it knows.
//
// NOTE: reads are read-only. Live field names/units must still be verified against a real
// device (the dev host currently has no route to 192.168.0.0/24, SIM removed) — see roadmap phase 1.
package ztesource

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"g5ts-agent/internal/mapper"
)

const zeroSession = "00000000000000000000000000000000"

// readEndpoint is one documented ubus read mapped into a Raw group.
type readEndpoint struct {
	module, method, group string
	args                  map[string]any // nil = {}
}

// Documented read endpoints. Methods and arguments are the ones the ZTE web UI itself uses
// (www/js/service_rpc.js, loop_manager.js). group selects the Raw field.
//
// get_wwaniface is the only source of the cellular address, gateway, DNS and interface name.
// It feeds both the IP and the traffic group and is read last, so its connect_status (the
// cellular one) wins over same-named fields of other calls.
var readEndpoints = []readEndpoint{
	{module: "zte_nwinfo_api", method: "nwinfo_get_netinfo", group: "net"},
	{module: "zwrt_zte_mdm.api", method: "get_sim_info", group: "sim"},
	{module: "zwrt_mc.device.manager", method: "get_device_info", group: "device"},
	{module: "zwrt_router.api", method: "router_get_status", group: "traffic"},
	{module: "zwrt_data", method: "get_wwandst", group: "traffic",
		args: map[string]any{"source_module": "web", "cid": 1, "type": 2}},
	{module: "zwrt_data", method: "get_wwaniface", group: "traffic",
		args: map[string]any{"source_module": "web", "cid": 1}},
}

// newRaw returns a Raw with all groups allocated.
func newRaw() mapper.Raw {
	return mapper.Raw{
		Net: map[string]string{}, Sim: map[string]string{}, Device: map[string]string{},
		Traffic: map[string]string{}, IP: map[string]string{},
	}
}

// store flattens one endpoint's reply into raw.
func (e readEndpoint) store(data map[string]any, raw mapper.Raw) {
	flatten("", data, raw.Group(e.group))
	if e.method == "router_get_status" || e.method == "get_wwaniface" {
		flatten("", data, raw.IP)
	}
}

// clean removes the firmware's "no value" placeholders (etc/config/zwrt_data_tmp and
// zte_nwinfo use '0' and 'null'), which would otherwise be reported as real data.
func clean(raw mapper.Raw) {
	for _, g := range []map[string]string{raw.Net, raw.Sim, raw.Device, raw.Traffic, raw.IP} {
		for k, v := range g {
			if v == "null" || v == "" {
				delete(g, k)
			}
		}
	}
	for k, v := range raw.IP {
		if v == "0" || v == "0.0.0.0" || v == "::" {
			delete(raw.IP, k)
		}
	}
	for _, k := range []string{"sim_iccid", "sim_imsi", "mdm_mcc", "spn_name_data"} {
		if raw.Sim[k] == "0" {
			delete(raw.Sim, k)
		}
	}
	for _, k := range []string{"nr5g_rsrp", "lte_rsrp", "nr5g_rssi", "lte_rssi"} {
		if v := raw.Net[k]; v == "0" { // 0 dBm is not a possible measurement
			delete(raw.Net, k)
		}
	}
}

// UbusSource reads a live G5TS. Safe for the agent's single-goroutine loop.
type UbusSource struct {
	BaseURL  string // e.g. https://192.168.0.1 (no trailing slash)
	Password string
	Client   *http.Client

	// The G5TS accepts only ONE web session: every login throws out the previous one, also a
	// person in the browser. So the frequently changing values are read without login, and the
	// rest comes from a cache that is refreshed only while the agent's own session is alive.
	ReloginAfter time.Duration // wait after losing the session to someone else (default 30 min)
	RefreshEvery time.Duration // interval of the reads that need the session (default 60 s)
	PauseFile    string        // unix time until which the agent leaves the login alone
	Logf         func(string, ...any)

	session  string
	id       int
	imei     string     // read once, it never changes
	cache    mapper.Raw // last complete read; Net unused
	cachedAt time.Time  // zero = nothing cached
	noLogin  time.Time  // no new login before this time
	paused   bool
	now      func() time.Time
}

// errNoSession means that the session is unknown to the device (expired or replaced).
var errNoSession = errors.New("no valid session")

// NewUbusSource builds a backend with a TLS-permissive client (the CPE uses a self-signed
// cert; the reference bridge likewise sets verify_tls=false). Timeout defaults to 15s.
func NewUbusSource(baseURL, password string) *UbusSource {
	return &UbusSource{
		BaseURL:      strings.TrimRight(baseURL, "/"),
		Password:     password,
		ReloginAfter: 30 * time.Minute, RefreshEvery: time.Minute, now: time.Now,
		Client: &http.Client{
			Timeout:   15 * time.Second,
			Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		},
	}
}

func (u *UbusSource) Name() string { return "ubus:" + u.BaseURL }

// rpcResult issues one ubus call and returns the data object (result[1]).
func (u *UbusSource) rpcResult(session, module, method string, args any) (map[string]any, error) {
	u.id++
	if args == nil {
		args = map[string]any{}
	}
	reqBody, err := json.Marshal([]any{map[string]any{
		"jsonrpc": "2.0", "id": u.id, "method": "call",
		"params": []any{session, module, method, args},
	}})
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/ubus/?t=%d", u.BaseURL, time.Now().Unix())
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", u.BaseURL+"/")
	resp, err := u.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("ubus %s.%s: HTTP %d", module, method, resp.StatusCode)
	}
	var arr []struct {
		Result []json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&arr); err != nil {
		return nil, fmt.Errorf("ubus %s.%s: decode: %w", module, method, err)
	}
	if len(arr) == 0 || len(arr[0].Result) < 1 {
		return nil, fmt.Errorf("ubus %s.%s: %w", module, method, errNoSession)
	}
	var code int
	_ = json.Unmarshal(arr[0].Result[0], &code)
	if code != 0 {
		return nil, fmt.Errorf("ubus %s.%s: code %d", module, method, code)
	}
	data := map[string]any{}
	if len(arr[0].Result) >= 2 {
		_ = json.Unmarshal(arr[0].Result[1], &data)
	}
	return data, nil
}

// g5tsPasswordHash = SHA256( SHA256(pw).UPPER + sault ).UPPER  (zte-cpe-rs g5ts_password_hash).
func g5tsPasswordHash(pw, sault string) string {
	h1 := strings.ToUpper(sha256Hex(pw))
	return strings.ToUpper(sha256Hex(h1 + sault))
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// login fetches the salt and establishes a session.
func (u *UbusSource) login() error {
	info, err := u.rpcResult(zeroSession, "zwrt_web", "web_login_info", nil)
	if err != nil {
		return fmt.Errorf("web_login_info: %w", err)
	}
	sault, _ := info["zte_web_sault"].(string)
	if sault == "" {
		return fmt.Errorf("web_login_info: no zte_web_sault in response")
	}
	res, err := u.rpcResult(zeroSession, "zwrt_web", "web_login",
		map[string]any{"password": g5tsPasswordHash(u.Password, sault)})
	if err != nil {
		return fmt.Errorf("web_login: %w", err)
	}
	sess, _ := res["ubus_rpc_session"].(string)
	if len(sess) != 32 {
		return fmt.Errorf("web_login: no valid ubus_rpc_session")
	}
	u.session = sess
	return nil
}

func (u *UbusSource) logf(f string, a ...any) {
	if u.Logf != nil {
		u.Logf(f, a...)
	}
}

// pausedUntil reads the pause file; missing or invalid content means not paused.
func (u *UbusSource) pausedUntil() time.Time {
	if u.PauseFile == "" {
		return time.Time{}
	}
	b, err := os.ReadFile(u.PauseFile)
	if err != nil {
		return time.Time{}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

// Fetch returns the live radio, SIM and connection state (read without login) on top of the
// cached values that need one. It fails if the device is unreachable or if there has never been
// a complete read.
func (u *UbusSource) Fetch() (mapper.Raw, error) {
	live, err := u.readPublic()
	if err != nil {
		return mapper.Raw{}, err
	}
	err = u.refresh()
	if u.cachedAt.IsZero() {
		if err == nil {
			err = errors.New("no complete read yet, login is on hold")
		}
		return mapper.Raw{}, err
	}
	return u.merge(live), nil
}

// refresh updates the cache if that is possible without disturbing anyone.
func (u *UbusSource) refresh() error {
	now := u.now()
	if until := u.pausedUntil(); now.Before(until) {
		if !u.paused {
			u.logf("G5TS login paused until %s", until.Format("15:04:05"))
		}
		u.paused, u.session = true, ""
		return nil
	}
	if u.paused {
		u.paused, u.noLogin = false, time.Time{}
		u.logf("G5TS login pause is over")
	}
	if u.session != "" {
		if now.Sub(u.cachedAt) < u.RefreshEvery {
			return nil
		}
		err := u.readAll()
		if err == nil || !errors.Is(err, errNoSession) {
			return err
		}
		u.session = ""
		// Also after an interruption or a device restart: that is typically when somebody is
		// working on the G5TS, and the radio values do not need the login anyway.
		u.noLogin = now.Add(u.ReloginAfter)
		u.logf("G5TS session gone (other login or device restart), next own login not before %s", u.noLogin.Format("15:04:05"))
		return nil
	}
	if now.Before(u.noLogin) {
		return nil
	}
	if err := u.login(); err != nil {
		u.noLogin = now.Add(u.ReloginAfter) // also avoids the login lock after a wrong password
		u.logf("G5TS login failed, next attempt not before %s: %v", u.noLogin.Format("15:04:05"), err)
		return err
	}
	u.logf("G5TS login ok")
	return u.readAll()
}

// readPublic reads what the web UI shows before the login (rpcd "unauthenticated" ACL).
func (u *UbusSource) readPublic() (mapper.Raw, error) {
	raw := newRaw()
	for _, e := range []readEndpoint{
		{module: "zte_nwinfo_api", method: "nwinfo_get_netinfo", group: "net"},
		{module: "zwrt_zte_mdm.api", method: "get_sim_info_before", group: "sim"},
		{module: "zwrt_router.api", method: "router_get_status_no_auth", group: "traffic"},
	} {
		data, err := u.rpcResult(zeroSession, e.module, e.method, nil)
		if err != nil {
			return raw, err
		}
		flatten("", data, raw.Group(e.group))
	}
	clean(raw)
	return raw, nil
}

// merge puts the live values over a copy of the cache.
func (u *UbusSource) merge(live mapper.Raw) mapper.Raw {
	raw := mapper.Raw{Net: live.Net, Sim: maps.Clone(u.cache.Sim), Device: maps.Clone(u.cache.Device),
		Traffic: maps.Clone(u.cache.Traffic), IP: maps.Clone(u.cache.IP)}
	maps.Copy(raw.Sim, live.Sim)
	if st := strings.ToLower(live.Sim["sim_states"]); st != "" && !strings.Contains(st, "ready") {
		delete(raw.Sim, "sim_iccid") // the cached card is no longer there
	}
	// current_wan_status is the cellular status only in PPP mode (not with a wired uplink).
	if v := live.Traffic["current_wan_status"]; v != "" && live.Traffic["opms_wan_mode"] == "PPP" {
		raw.Traffic["connect_status"] = v
	}
	if up, err := strconv.Atoi(raw.Device["device_uptime"]); err == nil {
		raw.Device["device_uptime"] = strconv.Itoa(up + int(u.now().Sub(u.cachedAt).Seconds()))
	}
	return raw
}

// readAll reads the endpoints that need the session into the cache.
func (u *UbusSource) readAll() error {
	raw := newRaw()
	for _, e := range readEndpoints {
		if e.group == "net" {
			continue // read without login
		}
		var args any
		if e.args != nil {
			args = e.args
		}
		data, err := u.rpcResult(u.session, e.module, e.method, args)
		if err != nil {
			return err
		}
		e.store(data, raw)
	}
	clean(raw)
	// get_device_info has no IMEI on the G5TS; the web login may read it from the config. Only
	// the IMEI is taken over, and a failure just leaves it empty.
	if u.imei == "" {
		if data, err := u.rpcResult(u.session, "uci", "get",
			map[string]any{"config": "zwrt_zte_mdm", "section": "device_info"}); err == nil {
			vals, _ := data["values"].(map[string]any)
			u.imei, _ = vals["imei"].(string)
		}
	}
	if raw.Device["imei"] == "" && u.imei != "" {
		raw.Device["imei"] = u.imei
	}
	u.cache, u.cachedAt = raw, u.now()
	return nil
}

// flatten writes every scalar leaf of v into dst keyed by its leaf name (last path element),
// as a string. Nested objects are descended; arrays are indexed. This is a pass-through so
// the mapper can pick the keys it knows without hardcoding an unverified schema.
func flatten(prefix string, v any, dst map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			flatten(k, val, dst)
		}
	case []any:
		for i, val := range t {
			flatten(prefix+"_"+strconv.Itoa(i), val, dst)
		}
	case string:
		if prefix != "" {
			dst[prefix] = t
		}
	case float64:
		if prefix != "" {
			dst[prefix] = strconv.FormatFloat(t, 'f', -1, 64)
		}
	case bool:
		if prefix != "" {
			dst[prefix] = strconv.FormatBool(t)
		}
	}
}
