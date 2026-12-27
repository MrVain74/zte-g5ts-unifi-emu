# zte-g5ts-unifi-emu

A standalone Go implementation of a UniFi inform agent for the **ZTE G5TS 5G CPE router**.
The agent makes the G5TS adopt into a **real UniFi console** (tested: UniFi Express 7,
UniFi OS 5.2.x) the same way an original **Ubiquiti U5G Max** would — including a real
GRE failover data path for cellular internet as backup WAN.

> **Status (as of 2026-12-26):** Successfully tested on firmware **B09**. The full
> adoption flow (inform protocol, AES-GCM encryption, authkey rotation) works against a
> real UniFi console. The GRE tunnel comes up on **both sides** and demonstrably carries
> real internet traffic over the G5TS's cellular connection (verified by pinging through
> the tunnel to the open internet, 0% packet loss). One known, pre-existing display issue
> remains open (see below).

## What this is — and isn't

- **Is:** a pure software client (inform protocol implementation + optional data-path
  setup) that runs on the device and announces itself to a UniFi controller. No root
  exploit or firmware modification is required to run the agent itself.
- **Isn't:** a way to "crack" ZTE devices or bypass licensing restrictions. Root access to
  your own device (needed to get the agent onto it and test it in the first place) is a
  **separate** topic, see next section.

## Credits / third-party tooling used

Root access to our own G5TS test device, used to install and test the agent, was obtained
via the excellent analysis tool by **Marius Angelmann**:

➡️ https://github.com/mariusangelmann/zte-g5ts-privilege-escalation

Root access is **not part of this repository** — it is obtained via the separate upstream
project (link above), which carries the exploit and its disclaimer. We **confirmed his
exploit also works on firmware B09** (his original write-up covered B07).

## Technical background

The agent is ported from a Python reference implementation (`unifi-hotspot-gateway`, a
research project emulating a UniFi cellular gateway), with G5TS-specific extensions:

| Go package | Content |
|---|---|
| `internal/inform` | TNBU packet codec, AES-CBC/GCM, zlib — the actual inform protocol |
| `internal/kv` | mgmt_cfg/system_cfg key=value parser |
| `internal/mapper` | ZTE-specific status fields → UniFi "mbb" cellular block |
| `internal/payload` | full inform payload construction |
| `internal/agent` | adoption state machine (pending → adopting → connected) |
| `internal/ztesource` | data source: SIM status, firmware fixtures, later live ubus data |
| `internal/datapath` | GRE tunnel + policy routing + NAT/firewall for the failover path |
| `internal/statestore` | persists the adoption authkey across restarts |

Details on the architecture, the inform protocol and the data path live directly in the code
of the respective `internal/` packages (see the table above) and in `deploy/ANLEITUNG.md`.

### 464XLAT/CLAT detection (IPv6-only cellular uplink)

Many modern cellular networks (including the one tested here) hand the modem **only an
IPv6 address**; IPv4 runs internally via 464XLAT/CLAT. `internal/ztesource/wan.go` detects
this automatically (a synthetic `v4-<iface>` interface) and derives the correct IPv4
address for the UniFi cellular status from it — no manual configuration needed.

### Known open issue: WAN status stays red

Despite a fully functional tunnel, the UniFi UI currently shows the 5G WAN connection as
disconnected (red). After in-depth analysis (UX7 server logs), the most likely cause is a
**validation bug in the current UniFi Network build** (10.6.111 / UniFi OS 5.2.17): the
controller rejects a cluster of 5G/LTE-specific `NetworkConf` fields
(`wan_5g_index`, `lan_tunnel_wan_device`, `wanMagicEnabled`, etc.) with
`WARN sanitize - Invalid key exists in NetworkConf payload` — even though the exact same
field is demonstrably set correctly in a different reference project against a different
controller version. The UniFi Express 7 has no UniFi OS 6.0 build yet (a prerequisite for
UniFi Network 11), so it isn't yet possible to test whether a newer version fixes this.

See also [UPDATES.md](UPDATES.md) for our policy on handling UniFi updates
(device firmware vs. controller software) with regard to this bug.

## Quick start (development/testing)

```bash
go test ./...
go vet ./...

# Static target binary for the G5TS (aarch64):
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags=-s -o g5ts-agent-arm64 ./cmd/g5ts-agent

# Dry run, no network:
go run ./cmd/g5ts-agent -print

# Against a real UniFi console (sends data!):
go run ./cmd/g5ts-agent -inform-url http://<ux7-ip>:8080/inform -mac <any-free-mac> \
    -state ~/.g5ts-agent-state.json
```

Further operating modes (LAN/WAN inform mode, data-path modes, device packaging) are
described in the respective module READMEs and in `deploy/ANLEITUNG.md`.

## Privacy

Device/SIM identifiers (IMEI, ICCID, IMSI, MSISDN, MAC, serial number) are masked by
default (`<redacted>`) in status files, and only stored in plain text on explicit request
(`-status-include-ids`). See `cmd/g5ts-agent/status.go`.

## Legal / security note

This project is the result of our own security research on **our own hardware**. No ZTE
firmware was modified, decompiled and redistributed, nor was any license term violated —
the agent is independent, original code implementing a publicly documented network
protocol. Use only on your own device, at your own risk. The root-access part lives in the
separate upstream project (link above) and has its own disclaimer there.

## License

Own code: see [`LICENSE`](LICENSE). The separate root-access part (upstream) has its own
license — see that repository.
