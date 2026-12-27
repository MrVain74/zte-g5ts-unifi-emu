// Package hostinfo samples the device's own load, memory and uptime from /proc (read-only)
// and determines the local address the controller sees.
package hostinfo

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"g5ts-agent/internal/payload"
)

// Sampler reads /proc. CPU usage is the delta between two calls.
type Sampler struct {
	Proc                string // "" -> /proc
	lastBusy, lastTotal uint64
}

func (s *Sampler) read(name string) string {
	p := s.Proc
	if p == "" {
		p = "/proc"
	}
	b, _ := os.ReadFile(filepath.Join(p, name))
	return string(b)
}

// Sample returns current metrics, or nil when /proc is not readable.
func (s *Sampler) Sample() *payload.HostMetrics {
	up := strings.Fields(s.read("uptime"))
	load := strings.Fields(s.read("loadavg"))
	if len(up) == 0 || len(load) < 3 {
		return nil
	}
	h := &payload.HostMetrics{Load1: load[0], Load5: load[1], Load15: load[2]}
	if f, err := strconv.ParseFloat(up[0], 64); err == nil {
		h.UptimeSec = int(f)
	}
	mem := map[string]int{}
	for _, l := range strings.Split(s.read("meminfo"), "\n") {
		if f := strings.Fields(l); len(f) >= 2 {
			mem[strings.TrimSuffix(f[0], ":")], _ = strconv.Atoi(f[1])
		}
	}
	if t := mem["MemTotal"]; t > 0 {
		avail, ok := mem["MemAvailable"]
		if !ok {
			avail = mem["MemFree"]
		}
		h.MemTotalKB, h.MemUsedKB = t, t-avail
		h.MemPercent = 100 * float64(t-avail) / float64(t)
	}
	// first line: cpu user nice system idle iowait irq softirq steal ...
	if f := strings.Fields(strings.SplitN(s.read("stat"), "\n", 2)[0]); len(f) >= 6 && f[0] == "cpu" {
		var total, idle uint64
		for i, v := range f[1:] {
			if i >= 8 { // guest time is already contained in user
				break
			}
			n, _ := strconv.ParseUint(v, 10, 64)
			total += n
			if i == 3 || i == 4 {
				idle += n
			}
		}
		busy := total - idle
		if s.lastTotal > 0 && total > s.lastTotal && busy >= s.lastBusy {
			h.CPUPercent = 100 * float64(busy-s.lastBusy) / float64(total-s.lastTotal)
		}
		s.lastBusy, s.lastTotal = busy, total
	}
	return h
}

// LocalIPv4 returns the address and dotted netmask this host uses to reach remote. It only
// asks the kernel for the route (UDP connect); no packet is sent.
func LocalIPv4(remote string) (ip, mask, iface string, err error) {
	c, err := net.Dial("udp4", net.JoinHostPort(remote, "9"))
	if err != nil {
		return "", "", "", err
	}
	defer c.Close()
	local := c.LocalAddr().(*net.UDPAddr).IP
	ifs, err := net.Interfaces()
	if err != nil {
		return "", "", "", err
	}
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(local) {
				return local.String(), net.IP(n.Mask).String(), i.Name, nil
			}
		}
	}
	return "", "", "", fmt.Errorf("hostinfo: no interface holds %s", local)
}

// InterfaceIPv4 returns the first IPv4 address and dotted netmask of an interface.
func InterfaceIPv4(name string) (ip, mask string, err error) {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return "", "", err
	}
	addrs, err := i.Addrs()
	if err != nil {
		return "", "", err
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return n.IP.String(), net.IP(n.Mask).String(), nil
		}
	}
	return "", "", fmt.Errorf("hostinfo: %s has no IPv4 address", name)
}

// LANGateway returns the default gateway if it lies in the subnet of ip/mask, otherwise
// fallback under the same condition, otherwise "". On the G5TS the default route is the
// cellular one, which must not be reported as LAN gateway. proc "" means /proc.
func LANGateway(proc, ip, mask, fallback string) string {
	m := net.ParseIP(mask).To4()
	if m == nil {
		return ""
	}
	subnet := net.IPNet{IP: net.ParseIP(ip).Mask(net.IPMask(m)), Mask: net.IPMask(m)}
	inside := func(g net.IP) bool { return g.To4() != nil && subnet.IP != nil && subnet.Contains(g) }
	if proc == "" {
		proc = "/proc"
	}
	b, _ := os.ReadFile(filepath.Join(proc, "net/route"))
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l) // Iface Destination Gateway Flags RefCnt Use Metric Mask ...
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		raw, err := hex.DecodeString(f[2])
		if err != nil || len(raw) != 4 {
			continue
		}
		g := make(net.IP, 4)
		binary.LittleEndian.PutUint32(g, binary.BigEndian.Uint32(raw))
		if inside(g) {
			return g.String()
		}
	}
	if g := net.ParseIP(fallback); inside(g) {
		return g.String()
	}
	return ""
}
