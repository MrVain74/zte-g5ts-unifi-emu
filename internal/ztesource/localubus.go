package ztesource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"g5ts-agent/internal/mapper"
)

// RunFunc executes one program and returns its stdout. Injected in tests.
type RunFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

// LocalUbusSource reads the status directly on the G5TS through the local ubus socket
// (`ubus call`), so it needs neither the web login nor a password. It only calls the read
// methods in readEndpoints plus `uci -q get`; it never sets anything.
type LocalUbusSource struct {
	UbusPath string // "" -> "ubus"
	UciPath  string // "" -> "uci"
	SysNet   string // "" -> /sys/class/net (interface MTU)
	Timeout  time.Duration
	Run      RunFunc
	Logf     func(string, ...any)

	failed map[string]bool // endpoints currently failing, to log changes only
}

// NewLocalUbusSource returns a source with device defaults.
func NewLocalUbusSource() *LocalUbusSource { return &LocalUbusSource{} }

func (l *LocalUbusSource) Name() string { return "local-ubus" }

func execRun(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second // do not hang on inherited pipes after a timeout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("%w: %s", err, msg)
		}
	}
	return out, err
}

func (l *LocalUbusSource) run(name string, args ...string) ([]byte, error) {
	to := l.Timeout
	if to == 0 {
		to = 6 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), to)
	defer cancel()
	if l.Run != nil {
		return l.Run(ctx, name, args...)
	}
	return execRun(ctx, name, args...)
}

func (l *LocalUbusSource) call(e readEndpoint) (map[string]any, error) {
	args := []byte("{}")
	if e.args != nil {
		var err error
		if args, err = json.Marshal(e.args); err != nil {
			return nil, err
		}
	}
	bin := l.UbusPath
	if bin == "" {
		bin = "ubus"
	}
	out, err := l.run(bin, "-S", "-t", "5", "call", e.module, e.method, string(args))
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(out, &data); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return data, nil
}

func (l *LocalUbusSource) uci(key string) string {
	bin := l.UciPath
	if bin == "" {
		bin = "uci"
	}
	out, err := l.run(bin, "-q", "get", key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (l *LocalUbusSource) note(name string, err error) {
	if l.failed == nil {
		l.failed = map[string]bool{}
	}
	if l.Logf != nil && l.failed[name] != (err != nil) {
		if err != nil {
			l.Logf("ubus %s failed: %v", name, err)
		} else {
			l.Logf("ubus %s works again", name)
		}
	}
	l.failed[name] = err != nil
}

// uciWAN mirrors the get_wwaniface fields; ZTE's own scripts read the same keys
// (sbin/ippassthrough_deal_odu.sh).
var uciWAN = []string{"connect_status", "ipv4_dev_name", "ipv4_address", "ipv4_gateway",
	"ipv4_netmask", "ipv4_dns_prefer", "ipv4_dns_standby"}

// Fetch reads every endpoint. A single failing endpoint only leaves its fields empty (the
// modem daemons may restart independently); an error is returned only if nothing answered.
func (l *LocalUbusSource) Fetch() (mapper.Raw, error) {
	raw := newRaw()
	var errs []error
	wanOK := false
	for _, e := range readEndpoints {
		data, err := l.call(e)
		l.note(e.module+" "+e.method, err)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", e.module, e.method, err))
			continue
		}
		e.store(data, raw)
		if e.method == "get_wwaniface" {
			wanOK = true
		}
	}
	if len(errs) == len(readEndpoints) {
		return raw, fmt.Errorf("local ubus: no endpoint answered: %w", errors.Join(errs...))
	}
	if !wanOK {
		// Do not let another call's connect_status stand in for the cellular one.
		delete(raw.Traffic, "connect_status")
		for _, k := range uciWAN {
			v := l.uci("zwrt_data_tmp.wwaniface1." + k)
			raw.IP[k] = v
			if k == "connect_status" {
				raw.Traffic[k] = v
			}
		}
	}
	if raw.Sim["sim_iccid"] == "" {
		raw.Sim["sim_iccid"] = l.uci("zwrt_zte_mdm.sim_info.sim_iccid")
	}
	if raw.Device["imei"] == "" {
		raw.Device["imei"] = l.uci("zwrt_zte_mdm.device_info.imei")
	}
	clean(raw)
	if dev := raw.IP["ipv4_dev_name"]; raw.IP["mtu"] == "" && ValidIface(dev) {
		dir := l.SysNet
		if dir == "" {
			dir = "/sys/class/net"
		}
		if b, err := os.ReadFile(filepath.Join(dir, dev, "mtu")); err == nil {
			raw.IP["mtu"] = strings.TrimSpace(string(b))
		}
	}
	return raw, nil
}

var ifaceRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

// ValidIface reports whether s is a safe Linux interface name.
func ValidIface(s string) bool { return ifaceRe.MatchString(s) }
