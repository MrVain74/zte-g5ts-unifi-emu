package payload

import "testing"

func dev() Device {
	return Device{
		Model: "UMBBE630", ModelDisplay: "U5G Max", FirmwareVersion: "8.0.4.19980",
		Country: "DE", MAC: "02:00:00:00:00:01", Hostname: "g5ts", IP: "192.168.1.71",
		Netmask: "255.255.255.0", Gateway: "192.168.1.1", ReportHostNetmask: true, Uptime: 123,
	}
}

func TestBuildReportsHostNetmask32(t *testing.T) {
	p := Build(dev(), map[string]any{"radio": map[string]any{}})
	if p["netmask"] != "255.255.255.255" {
		t.Errorf("netmask = %v, want /32 when ReportHostNetmask is set", p["netmask"])
	}
}

func TestBuildKeepsRealNetmaskWhenDisabled(t *testing.T) {
	d := dev()
	d.ReportHostNetmask = false
	p := Build(d, nil)
	if p["netmask"] != "255.255.255.0" {
		t.Errorf("netmask = %v, want 255.255.255.0", p["netmask"])
	}
}

func TestSerialIsUppercaseHexNoColons(t *testing.T) {
	p := Build(dev(), nil)
	if p["serial"] != "020000000001" {
		t.Errorf("serial = %v, want 020000000001", p["serial"])
	}
}

func TestMbbEmbedded(t *testing.T) {
	mbb := map[string]any{"mode": "failover"}
	p := Build(dev(), mbb)
	if _, ok := p["mbb"].(map[string]any); !ok {
		t.Fatal("mbb not embedded")
	}
	if p["model"] != "UMBBE630" || p["model_display"] != "U5G Max" {
		t.Errorf("model identity wrong: %v / %v", p["model"], p["model_display"])
	}
}

func TestHostMetrics(t *testing.T) {
	d := dev()
	d.Host = &HostMetrics{UptimeSec: 99, Load1: "0.5", MemTotalKB: 2, MemUsedKB: 1, CPUPercent: 12.34, MemPercent: 50}
	p := Build(d, nil)
	sys, st := p["system-stats"].(map[string]any), p["sys_stats"].(map[string]any)
	if p["uptime"] != 99 || sys["cpu"] != "12.3" || sys["uptime"] != "99" || st["mem_total"] != 2048 || st["loadavg_1"] != "0.5" {
		t.Errorf("host metrics not applied: %v %v %v", p["uptime"], sys, st)
	}
}
