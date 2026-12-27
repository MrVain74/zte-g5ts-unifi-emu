// Package agent is the inform client state machine: it makes the host look like an adopted
// UniFi U5G to the controller. Ported from uhg/agent.py.
//
// Adoption flow (UniFi Network 10.6.x):
//
//  1. inform with default key            -> HTTP 404 (device now "pending adoption")
//  2. operator clicks Adopt; next inform -> setparam{mgmt_cfg: authkey,cfgversion,use_aes_gcm}
//  3. inform with new authkey            -> setparam{mgmt_cfg, system_cfg, cfgversion}
//  4. inform reporting that cfgversion   -> noop{interval: 10}   (device "Connected")
//
// SSH vs L3: a real U5G Max can also be adopted over SSH (the controller runs
// `syswrapper.sh set-adopt <url> <key>` on the device's reported sshd_port). This agent
// deliberately relies on the L3 path (reporting a /32 netmask so the controller skips SSH)
// and, redundantly, also accepts an authkey delivered as a `cmd set-adopt` reply. Both
// paths carry the SAME authkey. See the project docs for the evidence.
package agent

import (
	"encoding/json"
	"fmt"
	"log"
	"time"

	"g5ts-agent/internal/inform"
	"g5ts-agent/internal/kv"
	"g5ts-agent/internal/mapper"
	"g5ts-agent/internal/netmode"
	"g5ts-agent/internal/payload"
	"g5ts-agent/internal/statestore"
	"g5ts-agent/internal/ztesource"
)

// Transport posts an inform packet and returns the HTTP status and body. net/http lives in
// the real implementation (HTTPTransport); tests inject a fake controller.
type Transport interface {
	Post(url string, body []byte) (status int, respBody []byte, err error)
}

// State is the adoption state the agent persists across informs (in memory here).
type State struct {
	Authkey    string
	CfgVersion string
	UseAESGCM  bool
	InformURL  string
	MgmtCfg    string
	SystemCfg  string
}

// Status is the coarse adoption status, mirroring the reference string values.
type Status string

const (
	StatusStarting    Status = "starting"
	StatusUnreachable Status = "unreachable"
	StatusPending     Status = "pending"
	StatusAdopting    Status = "adopting"
	StatusConnected   Status = "connected"
)

// Agent drives informs against a controller.
type Agent struct {
	Device    payload.Device
	Source    ztesource.Source
	Transport Transport
	InformURL string           // LAN mode / fallback target when Resolver is nil
	Resolver  netmode.Resolver // if set, provides the inform URL per mode (LAN or WAN)

	State     State
	Status    Status
	Interval  int // seconds until next inform (controller-driven)
	LastErr   string
	StatePath string // if set, adoption state is persisted here (authkey secret, mode 0600)
	Logger    *log.Logger

	// Host, if set, supplies live host metrics for every payload.
	Host func() *payload.HostMetrics
	// LastRaw is the most recent ZTE status used for a payload (input of the data plane).
	LastRaw mapper.Raw

	badKeyCount   int
	notFoundCount int
	now           func() int64 // injectable clock (unix seconds)
}

// New builds an agent with sane defaults (GCM on, 10s interval).
func New(d payload.Device, src ztesource.Source, tr Transport, informURL string) *Agent {
	return &Agent{
		Device: d, Source: src, Transport: tr, InformURL: informURL,
		State:    State{UseAESGCM: true},
		Status:   StatusStarting,
		Interval: 10,
		Logger:   log.Default(),
		now:      func() int64 { return time.Now().Unix() },
	}
}

func (a *Agent) key() string {
	if a.State.Authkey != "" {
		return a.State.Authkey
	}
	return inform.DefaultAuthkey
}

func (a *Agent) logf(f string, v ...any) {
	if a.Logger != nil {
		a.Logger.Printf(f, v...)
	}
}

// BuildPayload assembles the full inform payload for one URL.
func (a *Agent) BuildPayload(url string) (map[string]any, error) {
	raw, err := a.Source.Fetch()
	if err != nil {
		return nil, err
	}
	a.LastRaw = raw
	mbb := mapper.BuildMBB(raw)
	dev := a.Device
	if a.Host != nil {
		dev.Host = a.Host()
	}
	p := payload.Build(dev, mbb)
	adopted := a.State.Authkey != ""
	p["mac"] = a.Device.MAC
	p["default"] = !adopted
	p["inform_url"] = url
	cfg := a.State.CfgVersion
	if cfg == "" {
		cfg = "?"
	}
	p["cfgversion"] = cfg
	p["time"] = a.now()
	return p, nil
}

// InformOnce performs a single inform exchange. The target URL comes from the mode
// Resolver when set (LAN or WAN), otherwise from InformURL (unchanged LAN behaviour).
func (a *Agent) InformOnce() error {
	url := a.InformURL
	if a.Resolver != nil {
		u, err := a.Resolver.Resolve()
		if err != nil {
			// e.g. WAN peer not discovered yet -> treat as unreachable, retry next tick
			a.Status = StatusUnreachable
			a.LastErr = err.Error()
			return err
		}
		url = u
	}
	p, err := a.BuildPayload(url)
	if err != nil {
		return err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	key := a.key()
	pkt, err := inform.Encode(body, a.mac(), key, inform.EncodeOpts{GCM: a.State.UseAESGCM, Compress: true})
	if err != nil {
		return err
	}
	status, resp, err := a.Transport.Post(url, pkt)
	if err != nil {
		a.Status = StatusUnreachable
		a.LastErr = err.Error()
		return err
	}
	if status != 200 {
		a.handleHTTPError(status)
		return nil
	}
	a.InformURL = url
	a.State.InformURL = url
	a.badKeyCount = 0
	a.notFoundCount = 0
	if len(resp) >= 4 && string(resp[:4]) == "TNBU" {
		dec, err := inform.Decode(resp, key)
		if err != nil {
			a.LastErr = err.Error()
			return err
		}
		var msg map[string]any
		if err := json.Unmarshal(dec.Payload, &msg); err != nil {
			a.LastErr = err.Error()
			return err
		}
		a.handleResponse(msg)
	}
	return nil
}

func (a *Agent) mac() [6]byte {
	m, _ := inform.MACBytes(a.Device.MAC)
	return m
}

func (a *Agent) handleHTTPError(code int) {
	switch {
	case code == 404 && a.State.Authkey != "":
		a.notFoundCount++
		a.Status = StatusAdopting
		a.LastErr = "controller returned 404 while adopted (retry)"
		if a.notFoundCount >= 3 {
			a.logf("controller no longer knows us (404 x%d) -> back to default key", a.notFoundCount)
			a.resetAdoption()
		}
	case code == 404:
		a.Status = StatusPending
		a.LastErr = "waiting for adoption in UniFi Network"
	case code == 400 && a.State.Authkey != "":
		a.badKeyCount++
		if a.badKeyCount >= 3 {
			a.logf("authkey rejected 3x -> back to default key")
			a.resetAdoption()
		}
	default:
		a.LastErr = fmt.Sprintf("controller HTTP %d", code)
	}
}

func (a *Agent) resetAdoption() {
	a.State.Authkey = ""
	a.State.CfgVersion = ""
	a.State.MgmtCfg = ""
	a.State.SystemCfg = ""
	a.State.UseAESGCM = true
	a.badKeyCount = 0
	a.notFoundCount = 0
	a.Status = StatusPending
	a.saveState() // persist the cleared state so a restart does not resurrect a dead key
}

// snapshot converts the live State to the persisted form.
func (a *Agent) snapshot() statestore.Snapshot {
	return statestore.Snapshot{
		Authkey: a.State.Authkey, CfgVersion: a.State.CfgVersion, UseAESGCM: a.State.UseAESGCM,
		InformURL: a.State.InformURL, MgmtCfg: a.State.MgmtCfg, SystemCfg: a.State.SystemCfg,
	}
}

// LoadState restores a previously persisted adoption state (if StatePath is set and the
// file exists). A restored authkey puts the agent into "adopting" until the next inform
// confirms it, so a restart stays adopted instead of starting from the default key.
func (a *Agent) LoadState() error {
	if a.StatePath == "" {
		return nil
	}
	snap, found, err := statestore.Load(a.StatePath)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	a.State.Authkey = snap.Authkey
	a.State.CfgVersion = snap.CfgVersion
	a.State.UseAESGCM = snap.UseAESGCM
	a.State.MgmtCfg = snap.MgmtCfg
	a.State.SystemCfg = snap.SystemCfg
	if snap.InformURL != "" {
		a.State.InformURL = snap.InformURL
		if a.InformURL == "" {
			a.InformURL = snap.InformURL
		}
	}
	if a.State.Authkey != "" {
		a.Status = StatusAdopting
		a.logf("restored adoption state (cfg=%s) from %s", a.State.CfgVersion, a.StatePath)
	}
	return nil
}

// saveState persists the current State when StatePath is set. Failures are logged, not fatal.
func (a *Agent) saveState() {
	if a.StatePath == "" {
		return
	}
	if err := statestore.Save(a.StatePath, a.snapshot()); err != nil {
		a.logf("could not persist state to %s: %v", a.StatePath, err)
	}
}

func (a *Agent) handleResponse(msg map[string]any) {
	t, _ := msg["_type"].(string)
	a.logf("reply %s", t)
	switch t {
	case "setparam":
		a.setparam(msg)
	case "noop":
		a.Status = StatusConnected
		if iv, ok := toInt(msg["interval"]); ok && iv > 0 {
			a.Interval = iv
		}
	case "cmd":
		if cmd, _ := msg["cmd"].(string); cmd == "set-adopt" {
			a.applySetAdopt(msg)
		} else {
			a.logf("ignoring controller cmd %v", msg["cmd"])
		}
	case "reboot":
		a.logf("controller requested reboot -> re-applying (native agent does not reboot)")
	case "upgrade":
		a.logf("controller requested firmware upgrade -> ignored (nothing is flashed)")
	default:
		a.logf("unhandled inform reply %q", t)
	}
}

// applySetAdopt stores an authkey delivered via the SSH-style `cmd set-adopt` reply.
func (a *Agent) applySetAdopt(msg map[string]any) {
	key, _ := msg["key"].(string)
	if key == "" {
		key, _ = msg["authkey"].(string)
	}
	if len(key) != 32 {
		a.logf("set-adopt received without a valid authkey")
		return
	}
	if !isHex32(key) {
		a.logf("set-adopt received an invalid authkey")
		return
	}
	a.State.Authkey = lower(key)
	a.Status = StatusAdopting
	a.LastErr = ""
	a.Interval = 1
	a.logf("set-adopt: adoption key stored")
	a.saveState()
}

func (a *Agent) setparam(msg map[string]any) {
	if mg, ok := msg["mgmt_cfg"].(string); ok {
		a.State.MgmtCfg = mg
		kvm := kv.Parse(mg)
		if ak := kvm["authkey"]; ak != "" {
			a.State.Authkey = ak
			a.Status = StatusAdopting
		}
		if cv := kvm["cfgversion"]; cv != "" {
			a.State.CfgVersion = cv
		}
		if v, ok := kvm["use_aes_gcm"]; ok {
			a.State.UseAESGCM = v == "true"
		}
	}
	if cv, ok := msg["cfgversion"].(string); ok && cv != "" {
		a.State.CfgVersion = cv
	}
	if sc, ok := msg["system_cfg"].(string); ok {
		a.State.SystemCfg = sc
	}
	a.saveState()
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
