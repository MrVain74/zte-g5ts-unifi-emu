package ztesource

import (
	"strconv"

	"g5ts-agent/internal/mapper"
	"g5ts-agent/internal/payload"
)

// HostFromRaw takes uptime and memory of the G5TS from get_device_info, for an agent that runs
// on another machine. The firmware reports no CPU usage or load there (cpuinfo is empty), so
// those stay 0. It returns nil when the reply has no uptime.
func HostFromRaw(raw mapper.Raw) *payload.HostMetrics {
	up, err := strconv.Atoi(raw.Device["device_uptime"])
	if err != nil {
		return nil
	}
	h := &payload.HostMetrics{UptimeSec: up, Load1: "0.00", Load5: "0.00", Load15: "0.00"}
	total, _ := strconv.Atoi(raw.Device["total"])       // meminfo, in kB
	avail, err := strconv.Atoi(raw.Device["avaliable"]) // sic, firmware spelling
	if err != nil {
		avail, err = strconv.Atoi(raw.Device["free"])
	}
	if err == nil && total > 0 && avail >= 0 && avail <= total {
		h.MemTotalKB, h.MemUsedKB = total, total-avail
		h.MemPercent = 100 * float64(total-avail) / float64(total)
	}
	return h
}
