// Command g5ts-agent is the native UniFi-inform agent for the ZTE G5TS.
//
// It is built as a static ARM64 binary for the device (CGO_ENABLED=0 GOARCH=arm64) but
// also runs on the x86 dev host. For development it defaults to the simulated ZTE data
// source; on the device use -source local-ubus (reads the ZTE status over the local ubus).
//
// Modes:
//
//	-print            build one inform payload and print it as JSON, send nothing (safe)
//	-once             perform exactly one inform exchange, then exit
//	(default)         loop, informing on the controller-driven interval
//
// Nothing here flashes or roots the G5TS. By default the agent is a pure inform client; only
// -datapath apply changes the network configuration (GRE failover path, see internal/datapath).
package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"g5ts-agent/internal/agent"
	"g5ts-agent/internal/datapath"
	"g5ts-agent/internal/hostinfo"
	"g5ts-agent/internal/netmode"
	"g5ts-agent/internal/payload"
	"g5ts-agent/internal/ztesource"
)

// HTTPTransport is the real inform transport (headers match the reference emulator).
type HTTPTransport struct{ client *http.Client }

func (h *HTTPTransport) Post(url string, body []byte) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-binary")
	req.Header.Set("User-Agent", "AirControl Agent v1.0")
	resp, err := h.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, data, err
}

func main() {
	var (
		informURL   = flag.String("inform-url", "", "controller inform URL, e.g. http://192.168.1.1:8080/inform")
		mac         = flag.String("mac", "02:00:00:00:00:01", "device MAC the agent reports")
		model       = flag.String("model", "UMBBE630", "UniFi sysid (UMBBE630 = U5G Max)")
		modelDisp   = flag.String("model-display", "U5G Max", "human model name")
		firmware    = flag.String("firmware", "8.0.4.19980", "firmware version to report")
		country     = flag.String("country", "DE", "ISO-3166 alpha-2 (mcc_cc2 fallback)")
		ip          = flag.String("ip", "auto", "device IP reported to the controller; auto = local address used to reach it")
		netmask     = flag.String("netmask", "255.255.255.0", "real LAN netmask (determined automatically with -ip auto)")
		gateway     = flag.String("gateway", "auto", "LAN gateway reported to the controller; auto = default route if it lies in the own subnet, else the inform host")
		hostNM      = flag.Bool("report-host-netmask", true, "report /32 to steer the controller to the L3 path")
		source      = flag.String("source", "", "status source: sim, fixture, ubus (web login, needs -g5ts-url) or local-ubus (on the device); empty = derived from -fixture/-g5ts-url, else sim")
		fixture     = flag.String("fixture", "", "path to a ZTE fixture JSON (default: built-in sim source)")
		g5tsURL     = flag.String("g5ts-url", "", "live G5TS base URL, e.g. https://192.168.0.1 (password via env G5TS_PASSWORD)")
		relogin     = flag.Duration("g5ts-relogin-after", 30*time.Minute, "source ubus: wait this long before logging in again after someone else has logged in to the G5TS")
		pauseFile   = flag.String("g5ts-pause-file", "", "source ubus: file with a unix time; until then the agent does not log in to the G5TS")
		informMode  = flag.String("inform-mode", "lan", "inform mode: lan (L3 to -inform-url) or wan (IPv6 link-local on -wan-iface)")
		wanIface    = flag.String("wan-iface", "", "WAN mode: interface facing the UX7 (e.g. eth0)")
		wanPeerMAC  = flag.String("wan-peer-mac", "", "WAN mode: override the discovered peer MAC (else /proc/net/arp)")
		wanArpPath  = flag.String("wan-arp-path", "/proc/net/arp", "WAN mode: neighbour table path for peer discovery")
		statePath   = flag.String("state", "", "JSON state file for authkey persistence (mode 0600); empty = no persistence")
		printOnly   = flag.Bool("print", false, "build one payload, print JSON, send nothing")
		once        = flag.Bool("once", false, "perform a single inform exchange, then exit")
		dpMode      = flag.String("datapath", "off", "GRE datapath: off, dry-run (log the commands only) or apply (changes the network of THIS machine)")
		dpDown      = flag.Bool("datapath-down", false, "remove everything the datapath has set up, then exit")
		guardFlag   = flag.Bool("guard", false, "run the agent as a child and remove the datapath if it crashes (needs -datapath apply)")
		greRem      = flag.String("gre-remote", "", "UX7 end of the GRE tunnel (default: host of the inform URL)")
		timeout     = flag.Duration("timeout", 15*time.Second, "HTTP timeout")
		statusFile  = flag.String("status-file", "", "read-only: after each inform, atomically write the last ZTE status as JSON here (no extra device calls)")
		statusIDs   = flag.Bool("status-include-ids", false, "status file: include IMEI/ICCID/IMSI instead of masking them")
		tlsInsecure = flag.Bool("tls-insecure", false, "skip TLS certificate verification for -inform-url (self-signed local controller)")
	)
	flag.Parse()

	if *dpDown {
		n, err := datapath.CoexTeardown(datapath.SystemExec{Logf: log.Printf})
		if err != nil {
			log.Fatalf("datapath teardown: %v", err)
		}
		log.Printf("datapath teardown: %d changes", n)
		return
	}
	if *guardFlag && *dpMode != "apply" {
		log.Fatal("-guard needs -datapath apply")
	}
	if *guardFlag && !guarded() {
		os.Exit(runGuarded(func() error {
			_, err := datapath.CoexTeardown(datapath.SystemExec{Logf: log.Printf})
			return err
		}))
	}
	var dp *datapath.Manager
	switch *dpMode {
	case "off":
	case "dry-run", "apply":
		dp = &datapath.Manager{X: datapath.SystemExec{Logf: log.Printf}, Dry: *dpMode == "dry-run", Logf: log.Printf}
	default:
		log.Fatalf("unknown -datapath %q (use off, dry-run or apply)", *dpMode)
	}
	if dp != nil && *source != "local-ubus" && *dpMode == "apply" {
		log.Fatal("-datapath apply needs -source local-ubus: the uplink data must describe this machine")
	}

	kind := *source
	if kind == "" {
		switch {
		case *g5tsURL != "":
			kind = "ubus"
		case *fixture != "":
			kind = "fixture"
		default:
			kind = "sim"
		}
	}
	var src ztesource.Source
	switch kind {
	case "sim":
		src = ztesource.NewSimSource()
	case "local-ubus":
		l := ztesource.NewLocalUbusSource()
		l.Logf = log.Printf
		src = l
	case "ubus":
		pw := os.Getenv("G5TS_PASSWORD")
		if *g5tsURL == "" || pw == "" {
			log.Fatal("source ubus needs -g5ts-url and the G5TS_PASSWORD env")
		}
		us := ztesource.NewUbusSource(*g5tsURL, pw)
		us.ReloginAfter, us.PauseFile, us.Logf = *relogin, *pauseFile, log.Printf
		src = us
	case "fixture":
		fs, err := ztesource.NewFixtureSource(*fixture)
		if err != nil {
			log.Fatalf("fixture: %v", err)
		}
		src = fs
	default:
		log.Fatalf("unknown -source %q", kind)
	}

	dev := payload.Device{
		Model: *model, ModelDisplay: *modelDisp, FirmwareVersion: *firmware, Country: *country,
		MAC: *mac, Hostname: "g5ts", IP: *ip, Netmask: *netmask, Gateway: *gateway,
		ReportHostNetmask: *hostNM,
	}

	httpClient := &http.Client{Timeout: *timeout}
	if *tlsInsecure {
		httpClient.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
	tr := &HTTPTransport{client: httpClient}
	a := agent.New(dev, src, tr, *informURL)
	if kind == "local-ubus" { // only on the device do /proc values describe the device
		sampler := &hostinfo.Sampler{}
		a.Host = sampler.Sample
	}
	if kind == "ubus" { // remote: the G5TS reports its own uptime and memory
		a.Host = func() *payload.HostMetrics { return ztesource.HostFromRaw(a.LastRaw) }
	}
	if *statePath != "" {
		a.StatePath = *statePath
		if err := a.LoadState(); err != nil {
			log.Fatalf("load state: %v", err)
		}
	}

	// Select the inform mode. Only the network-specific target differs; the whole adoption
	// core is shared. Automatic LAN/WAN detection is deliberately NOT implemented (it cannot
	// be decided reliably off-device) — the mode is explicit.
	switch netmode.Mode(*informMode) {
	case netmode.ModeLAN:
		// keep the proven L3 path via InformURL (a.Resolver stays nil)
	case netmode.ModeWAN:
		if *wanIface == "" {
			log.Fatal("-wan-iface is required for -inform-mode=wan")
		}
		var peers netmode.PeerSource
		if *wanPeerMAC != "" {
			mac, err := net.ParseMAC(*wanPeerMAC)
			if err != nil {
				log.Fatalf("-wan-peer-mac: %v", err)
			}
			peers = netmode.StaticPeers{MAC: mac}
		} else {
			peers = netmode.ArpPeers{Path: *wanArpPath}
		}
		a.Resolver = netmode.WANResolver{Iface: *wanIface, Peers: peers}
	default:
		log.Fatalf("unknown -inform-mode %q (use lan or wan; auto is not yet supported)", *informMode)
	}

	// resolveURL is the current inform target for logging/-print.
	resolveURL := func() string {
		if a.Resolver != nil {
			if u, err := a.Resolver.Resolve(); err == nil {
				return u
			}
			return "(WAN peer not discovered yet)"
		}
		if *informURL != "" {
			return *informURL
		}
		return "http://unifi:8080/inform"
	}

	autoGateway := func(addr, mask string) {
		if *gateway != "auto" {
			return
		}
		host := ""
		if u, err := url.Parse(resolveURL()); err == nil {
			host = u.Hostname()
		}
		a.Device.Gateway = hostinfo.LANGateway("", addr, mask, host)
	}

	// refreshIP keeps the reported address current (DHCP may change it).
	refreshIP := func() {
		if *ip != "auto" {
			autoGateway(*ip, *netmask)
			return
		}
		var addr, mask string
		var err error
		if *informMode == string(netmode.ModeWAN) {
			addr, mask, err = hostinfo.InterfaceIPv4(*wanIface)
		} else if u, perr := url.Parse(resolveURL()); perr != nil {
			err = perr
		} else {
			addr, mask, _, err = hostinfo.LocalIPv4(u.Hostname())
		}
		if err != nil {
			log.Printf("own address unknown: %v", err)
			return
		}
		a.Device.IP, a.Device.Netmask = addr, mask
		autoGateway(addr, mask)
	}
	if *ip == "auto" {
		a.Device.IP = ""
	}
	if *gateway == "auto" {
		a.Device.Gateway = ""
	}
	refreshIP()

	// writeStatus serializes the status the agent already holds (a.LastRaw) to -status-file.
	// It never touches the device: no login, no extra/free ubus call, nothing is changed on
	// the G5TS. Identifiers are masked unless -status-include-ids is given.
	maskIDs := !*statusIDs
	writeStatus := func() {
		if *statusFile == "" {
			return
		}
		var ageSec int64
		var ageKnown bool
		if ca, ok := src.(cacheAger); ok {
			if d, known := ca.CacheAge(); known {
				ageSec, ageKnown = int64(d.Seconds()), true
			}
		}
		snap := buildStatusSnapshot(a, src.Name(), maskIDs, time.Now().Unix(), ageSec, ageKnown)
		if err := writeStatusFile(*statusFile, snap); err != nil {
			log.Printf("status file: %v", err) // non-fatal: never stops the agent
		}
	}

	if *printOnly {
		p, err := a.BuildPayload(resolveURL())
		if err != nil {
			log.Fatalf("build payload: %v", err)
		}
		out, _ := json.MarshalIndent(p, "", "  ")
		fmt.Println(string(out))
		writeStatus()
		return
	}

	if a.Resolver == nil && *informURL == "" {
		log.Fatal("-inform-url is required for LAN mode (or use -print, or -inform-mode=wan)")
	}

	log.Printf("g5ts-agent: mode=%s source=%s model=%s mac=%s -> %s",
		*informMode, src.Name(), dev.Model, dev.MAC, resolveURL())
	syncDatapath := func() {
		if dp == nil {
			return
		}
		remote, local := greRemote(*greRem, resolveURL()), ""
		if remote != "" {
			local, _, _, _ = hostinfo.LocalIPv4(remote)
		}
		want, why := wantedDatapath(a.State.Authkey != "", a.State.SystemCfg, ztesource.WANFromRaw(a.LastRaw, hostinfo.InterfaceIPv4), local, remote)
		_ = dp.Sync(want, why) // logs by itself; retried on the next tick
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	quit := func() {
		if dp != nil {
			_ = dp.Down("agent stops")
		}
	}
	for {
		refreshIP()
		if err := a.InformOnce(); err != nil {
			log.Printf("inform failed: %v", err)
		} else {
			log.Printf("status=%s interval=%ds cfg=%s", a.Status, a.Interval, a.State.CfgVersion)
			writeStatus() // only on a successful inform, so a stale LastRaw never gets a fresh timestamp
		}
		syncDatapath()
		if *once {
			quit()
			if a.Status == agent.StatusConnected {
				os.Exit(0)
			}
			os.Exit(1)
		}
		select {
		case s := <-stop:
			log.Printf("signal %v, stopping", s)
			quit()
			return
		case <-time.After(time.Duration(a.Interval) * time.Second):
		}
	}
}
