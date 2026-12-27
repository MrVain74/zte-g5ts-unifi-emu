// Read-only status provisioning.
//
// The agent already holds the complete ZTE status of the current session in a.LastRaw
// (filled by BuildPayload -> Source.Fetch() on every inform: the UbusSource cache plus the
// login-free live reads). The -status-file option serializes THAT in-memory snapshot to a
// JSON file after a SUCCESSFUL inform. It performs NO device I/O of its own: no login, no
// extra or free ubus call, nothing is written to or changed on the G5TS.
//
// Freshness (see internal/ztesource/ubus.go):
//   - net      : live on every Fetch (readPublic, no login)
//   - sim      : live overlay (get_sim_info_before) over the cached get_sim_info
//   - device   : from the session cache; device_uptime is extrapolated
//   - traffic  : connect_status live in PPP mode, the rest from the cache
//   - ip       : from the session cache
//
// "time" is the last successful inform/fetch (only written on success); "cache_age_seconds"
// is the age of the login-only subset, so a reader can tell fresh fields from stale ones.
//
// Privacy: device/SIM identifiers (IMEI/ICCID/IMSI/MSISDN/MAC/SN) are masked by default;
// -status-include-ids reveals them. Keys that look like a credential or session token are
// ALWAYS masked, regardless of that flag. Masking is key-based and conservative because the
// real device field names are not yet verified (single-session capture still pending).
package main

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"time"

	"g5ts-agent/internal/agent"
)

// identifierSubstrings: a key is an identifier if its lower-case name CONTAINS one of these.
// Substring (not exact) so unexpected field names like wlan_mac_address, sta_mac, host_imei
// are also caught. Masked unless -status-include-ids is given.
var identifierSubstrings = []string{"mac", "imei", "iccid", "imsi", "msisdn", "meid", "bssid", "esn"}

// identifierKeysExact: identifier keys that are too short/ambiguous for a substring rule
// (e.g. "sn" would hit "nr5g_snr"). Matched on the full lower-case key only.
var identifierKeysExact = map[string]bool{
	"sn": true, "serial": true, "serial_number": true, "device_sn": true,
	"mdn": true, "phone_number": true,
}

// secretSubstrings mark credential/session material that is masked ALWAYS (even with
// -status-include-ids). A status export must never carry these.
var secretSubstrings = []string{
	"password", "passwd", "psk", "secret", "token", "session", "sault", "authkey", "privkey", "_key",
}

// macValueRE matches a MAC-shaped value under ANY key (belt-and-suspenders next to the key
// rules): catches MAC addresses that sit under an unforeseen field name or inside a list.
var macValueRE = regexp.MustCompile(`([0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}`)

// fieldFreshness documents, per group, where the data comes from (see package doc above).
var fieldFreshness = map[string]string{
	"net":     "live",
	"sim":     "mixed",
	"device":  "cache",
	"traffic": "mixed",
	"ip":      "cache",
}

const snapshotNote = "time=letzter erfolgreicher Inform/Abruf (nur bei Erfolg geschrieben); " +
	"cache_age_seconds=Alter der nur per Login lesbaren Felder (device/ip, Teile sim/traffic); " +
	"net ist live. Kennungen key- UND wertbasiert maskiert (inkl. MAC-foermiger Werte)."

// cacheAger is implemented by sources that keep a login-only cache (UbusSource). It lets the
// status file report how old that cached subset is. Read-only: it exposes an existing
// timestamp and does no device I/O.
type cacheAger interface {
	CacheAge() (time.Duration, bool)
}

// statusSnapshot is the read-only view written to the status file.
type statusSnapshot struct {
	Time              int64                        `json:"time"`
	CacheAgeSeconds   *int64                       `json:"cache_age_seconds,omitempty"`
	CacheAgeKnown     bool                         `json:"cache_age_known"`
	AdoptionStatus    string                       `json:"adoption_status"`
	CfgVersion        string                       `json:"cfgversion"`
	Source            string                       `json:"source"`
	IdentifiersMasked bool                         `json:"identifiers_masked"`
	Freshness         map[string]string            `json:"freshness"`
	Note              string                       `json:"note"`
	Raw               map[string]map[string]string `json:"raw"`
}

func containsAny(lk string, subs []string) bool {
	for _, s := range subs {
		if strings.Contains(lk, s) {
			return true
		}
	}
	return false
}

// isSecretKey reports whether a key looks like credential/session material.
func isSecretKey(k string) bool { return containsAny(strings.ToLower(k), secretSubstrings) }

// isIdentifierKey reports whether a key names a device/SIM identifier.
func isIdentifierKey(k string) bool {
	lk := strings.ToLower(k)
	return identifierKeysExact[lk] || containsAny(lk, identifierSubstrings)
}

// maskGroup copies a field group. Secrets are masked always; identifiers (by key name) and
// MAC-shaped values (under any key) are masked when maskIDs is set.
func maskGroup(src map[string]string, maskIDs bool) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		switch {
		case isSecretKey(k):
			out[k] = "<secret>"
		case maskIDs && isIdentifierKey(k):
			out[k] = "<redacted>"
		default:
			if maskIDs {
				v = macValueRE.ReplaceAllString(v, "<redacted>")
			}
			out[k] = v
		}
	}
	return out
}

// buildStatusSnapshot assembles the snapshot from data the agent already holds. It reads
// nothing from the device. cacheKnown=false (e.g. sim/fixture sources) omits the cache age.
func buildStatusSnapshot(a *agent.Agent, srcName string, maskIDs bool, now, cacheAgeSec int64, cacheKnown bool) statusSnapshot {
	r := a.LastRaw
	snap := statusSnapshot{
		Time:              now,
		CacheAgeKnown:     cacheKnown,
		AdoptionStatus:    string(a.Status),
		CfgVersion:        a.State.CfgVersion,
		Source:            srcName,
		IdentifiersMasked: maskIDs,
		Freshness:         fieldFreshness,
		Note:              snapshotNote,
		Raw: map[string]map[string]string{
			"net":     maskGroup(r.Net, maskIDs),
			"sim":     maskGroup(r.Sim, maskIDs),
			"device":  maskGroup(r.Device, maskIDs),
			"traffic": maskGroup(r.Traffic, maskIDs),
			"ip":      maskGroup(r.IP, maskIDs),
		},
	}
	if cacheKnown {
		v := cacheAgeSec
		snap.CacheAgeSeconds = &v
	}
	return snap
}

// writeStatusFile writes the snapshot atomically (temp file + rename), mode 0600.
func writeStatusFile(path string, snap statusSnapshot) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keep "<redacted>" readable instead of \u003c…\u003e
	enc.SetIndent("", "  ")
	if err := enc.Encode(snap); err != nil { // Encode appends a trailing newline
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
