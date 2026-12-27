// Package payload builds the inform JSON a UniFi U5G (UMBB) device sends. Ported from the
// relevant parts of uhg/payload.py; the mbb block itself comes from package mapper.
//
// The reference reports netmask /32 on purpose (report_host_netmask): a device on the
// controller's own subnet is otherwise adopted over SSH (ubnt/ubnt + set-inform), which a
// device we do not have SSH login for cannot satisfy, stalling adoption. A /32 makes the
// subnet test fail so the controller falls back to the L3 inform path and delivers the
// authkey in the inform reply. See docs for the full SSH-vs-L3 discussion.
package payload

import "strconv"

// Device holds the stable identity/host facts a native agent reports. On the real G5TS
// these are filled from the device; for local/sim runs they are set explicitly.
type Device struct {
	Model             string // UniFi sysid, e.g. "UMBBE630" (U5G Max)
	ModelDisplay      string // "U5G Max"
	FirmwareVersion   string // e.g. "8.0.4.19980"
	Country           string // ISO-3166 alpha-2, also the mbb radio mcc_cc2 fallback
	MAC               string // device MAC "aa:bb:cc:dd:ee:ff"
	Hostname          string
	IP                string
	Netmask           string
	Gateway           string
	ReportHostNetmask bool // report /32 to steer the controller to the L3 inform path
	Uptime            int
	Host              *HostMetrics // live /proc values; nil keeps the benign defaults
}

// HostMetrics are the device's own load figures (package hostinfo samples them).
type HostMetrics struct {
	UptimeSec              int
	Load1, Load5, Load15   string
	MemTotalKB, MemUsedKB  int
	CPUPercent, MemPercent float64
}

// Build assembles the top-level inform payload around an already-built mbb block.
// Host metrics (cpu/mem/load) default to benign values here; on the device they are
// sampled from /proc. The controller requires the mandatory keys and a valid mbb.radio.
func Build(d Device, mbb map[string]any) map[string]any {
	netmask := d.Netmask
	if d.ReportHostNetmask {
		netmask = "255.255.255.255"
	}
	uptime := d.Uptime
	sysStats := map[string]any{"loadavg_1": "0.00", "loadavg_5": "0.00", "loadavg_15": "0.00", "mem_total": 0, "mem_used": 0}
	cpu, mem := "0.0", "0"
	if h := d.Host; h != nil {
		uptime = h.UptimeSec
		sysStats = map[string]any{"loadavg_1": h.Load1, "loadavg_5": h.Load5, "loadavg_15": h.Load15,
			"mem_total": h.MemTotalKB * 1024, "mem_used": h.MemUsedKB * 1024}
		cpu = strconv.FormatFloat(h.CPUPercent, 'f', 1, 64)
		mem = strconv.FormatFloat(h.MemPercent, 'f', 1, 64)
	}
	serial := macSerial(d.MAC)
	ifTable := []map[string]any{{
		"name": "br0", "mac": d.MAC, "ip": d.IP, "netmask": d.Netmask, "up": true,
		"rx_bytes": 0, "tx_bytes": 0, "rx_packets": 0, "tx_packets": 0,
	}}
	return map[string]any{
		"model":         d.Model,
		"model_display": d.ModelDisplay,
		"version":       d.FirmwareVersion,
		"board_rev":     1,
		"serial":        serial,
		"hostname":      d.Hostname,
		"ip":            d.IP,
		"netmask":       netmask,
		"gateway_ip":    d.Gateway,
		"state":         1,
		"uptime":        uptime,
		"isolated":      false,
		"locating":      false,
		"if_table":      ifTable,
		"port_table": []map[string]any{{
			"port_idx": 1, "name": "Port 1", "media": "GE", "up": true,
			"speed": 1000, "full_duplex": true, "is_uplink": true, "enable": true,
			"rx_bytes": 0, "tx_bytes": 0,
		}},
		"sys_stats":    sysStats,
		"system-stats": map[string]any{"cpu": cpu, "mem": mem, "uptime": itoa(uptime)},
		"mbb":          mbb,
	}
}

func macSerial(mac string) string {
	out := make([]byte, 0, 12)
	for _, c := range mac {
		switch {
		case c >= 'a' && c <= 'f':
			out = append(out, byte(c-'a'+'A'))
		case (c >= '0' && c <= '9') || (c >= 'A' && c <= 'F'):
			out = append(out, byte(c))
		}
	}
	return string(out)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
