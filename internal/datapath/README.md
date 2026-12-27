# internal/datapath — GRE-Failover-Datapath (nur Logik, Phase B)

Erzeugt die Netzwerkkommandos für den Betriebsmodus **failover** (G5TS als mobiler Backup-WAN-Uplink
der UX7). **Führt in Phase B nichts aus** — kein `ip`, `iptables`, `ip6tables`, `sysctl`, `nft`.
Das Paket nimmt Parameter entgegen, validiert sie und liefert die Kommandos als Daten (`[]Command`),
die `Render` als lesbares Dry-Run-Skript ausgibt.

## Datenfluss (failover, nachgewiesen)
```
UX7 ──GRE über LAN──▶ gre1 ──Policy-Routing (Tab. 3) + NAT──▶ wwan0 ──▶ 5G-Mobilfunknetz
```

## Herkunft der Logik

Zwei Referenzen wurden abgeglichen; **maßgeblich ist die Original-Firmware** (nachgewiesenes Verhalten):

| Baustein | Firmware `activate_mbb_network_inet_interface.sh` | uhg `datapath.py` |
|---|---|---|
| GRE-Aufbau `ip tunnel add … mode gre … ttl 255` | `:416` | `ensure_gre` |
| Tunnel-Adresse + MTU 1476 | `:253,456` / `GRE_MTU_DEFAULT=1476` | `ensure_gre`, `GRE_MTU=1476` |
| Peer = Tunnel-IP + 1 | `get_tun_remote_ip :20-24` | `peer_ip` |
| Policy-Routing Tabelle 3 + Regeln | `:310-314` | `_rules`/`set_uplink` (Tab. 100) |
| NAT DNAT/SNAT GRE↔wwan0 | `:268-275` | `ruleset` (nft, wlan0) |
| Firewall FORWARD-Regeln | `:277-299` | `ruleset` forward-chain |
| MSS-Clamp (v4 −40, v6 −60) | `activate_finalize :436-456` | `mss`/`ruleset` (nur v4) |
| DNS-Hostrouten auf wwan0 | `:383-390` | — |
| Wiederherstellung (force rebuild) | via `uiwwand_event.sh EVENT_CONNECTED` | `ensure_gre(force)` + 30-s-Thread |

## Abweichungen zur Python-Referenz (`uhg/datapath.py`) — bewusst und dokumentiert

1. **Backend iptables statt nftables.** uhg baut eine `table inet uhg` (nft); dieses Paket erzeugt die
   **iptables/ip-Regeln der Original-Firmware**, weil das die nachgewiesene U5G-Max-Mechanik ist.
   → **OFFEN (Gerät):** welches Backend die G5TS bereitstellt (iptables vs. nft) und wie die neuen Regeln
     mit dem **bestehenden ZTE-Netfilter** koexistieren.
2. **Uplink wwan0 (Mobilfunk) statt wlan0 (WLAN-Hotspot).** uhg NATet auf einen WLAN-Hotspot; wir NATen —
   wie die Firmware im failover-Zweig — auf das Mobilfunk-Interface mit expliziten DNAT/SNAT auf die
   Tunnel-Gegenstelle (Peer-IP).
3. **Nicht portierte uhg-Extras** (Hotspot-Produktlogik, nicht Teil der U5G-Max-Firmware): DNS-Spoofing/
   Probe-Beantwortung auf gre1 (standby/active), `TCP_ACCEPT_PORT`-Health-Checks, Pfad-MTU-Binärsuche
   (`probe_path_mtu`), `recent_dst`-Set, Counter.
4. **Teardown gezielt statt pauschal.** Die Firmware macht `iptables -F` (würde die ZTE-Regeln mitlöschen);
   dieses Paket entfernt per `-D` nur die selbst gesetzten Regeln (Koexistenz; am Gerät zu verifizieren).

## Routing-Tabelle 3 — Hinweis
Die Firmware nutzt im failover-Zweig die **Mobilfunk-ADRESSE** als `default via` in Tabelle 3
(`:310 ip route add table 3 default via $ipv4_address`), nicht ein separates Gateway. Originalgetreu übernommen.

## Schnittstelle

```go
p := datapath.Params{ LANIface, LocalLANIP, GatewayIP, GREIface, TunnelIP, TunnelMask,
                      WWANIface, CellIP, CellMask, PrimaryDNS, SecondaryDNS, WWANMTU, RouteTable }
cmds, err := datapath.Plan(datapath.ModeFailover, p)   // voller Aufbau
cmds, err  = datapath.RecoverPlan(datapath.ModeFailover, p) // nach Tunnelverlust
cmds, err  = datapath.Teardown(p)                      // gezielter Abbau
fmt.Print(datapath.Render(cmds))                       // Dry-Run-Ausgabe
d, _ := p.Derive()  // PeerIP, Prefix, Subnet, EffMTU, IPv4MSS, IPv6MSS
```

### Benötigte Eingabedaten (Quellen)
- **system_cfg (Controller, nach Adoption):** `mbb.gre.tunnel.ip` → `TunnelIP`, `mbb.gre.tunnel.netmask` → `TunnelMask`.
- **LAN (lokal):** `LocalLANIP` (eigene LAN-IP), `GatewayIP` (Default-GW = UX7), `LANIface`.
- **ZTE-ubus (Mobilfunk):** `CellIP`, `CellMask`, `PrimaryDNS`, `SecondaryDNS`, `WWANMTU`.

## Geplante Integration (noch NICHT verdrahtet — löst sonst echte Netzwerkaktionen aus)
- `internal/agent`: nach Adoption `system_cfg` auswerten (kv-Parser vorhanden) → `TunnelIP/Mask`.
- `internal/ztesource`: liefert `CellIP/Mask/DNS/MTU` (bereits gemappt; Live-Feldabgleich offen).
- `internal/netmode`: liefert `GatewayIP`/`LocalLANIP`/`LANIface` (Peer-/Gateway-Ermittlung, analog `ArpPeers`).
- `internal/payload`/`statestore`: unverändert; keine Datapath-Berührung.
Reihenfolge am Gerät später: Adoption/Inform → system_cfg → `Plan` → (Freigabe) Ausführung.

## Phase-C-Abgleich (2026-12-22)
Zeilenweise gegen `activate_mbb_network_inet_interface.sh` geprüft; Ergebnis in
`u5gmax-firmware/DIFF_DATAPATH_VS_FIRMWARE_2026-12-22.md` (Vergleichstabelle). Der GRE-/wwan0-/NAT-/
Firewall-/Routing-/MSS-Kern ist IDENTISCH bzw. funktional gleichwertig. Zwei firmware-belegte
Treuekorrekturen angewandt: `icmp_errors_use_inbound_ifaddr=1` ergänzt; wwan0 „up" ohne MTU (MTU erst im
Finalize). 21 Tests grün.

## Vertagte Entscheidungen (2026-12-22, bestätigt)
- **iptables vs. nft:** vertagt, bis die **echte G5TS-Firmware** untersucht ist (Backend dann wählen).
- **CellGW (DNS-Skip §3.1):** noch nicht ergänzen; zuerst klären, ob/wie das Gateway aus den realen
  Modemdaten (ZTE-ubus) kommt.
- **dnsmasq-Resolver auf gre1:** als offene Funktion geführt, nicht implementiert.
- **conntrack-Flush:** zurückgestellt bis zur Festlegung der Recovery-/Repair-Strategie.

## Noch nicht umgesetzt
- `primary_internet` (nur architektonisch vorgesehen; `Plan` meldet „not implemented").
- Tatsächliche Ausführung/Repair-Schleife (bewusst erst nach Freigabe; Phase D Gerät).
- IPv6-Adress-/Routen-Aufbau der Firmware (`activate_ipv6`) — hier nur der v6-MSS-Clamp.
- **dnsmasq-Resolver auf gre1** (Firmware :316-330) — Konfigdatei + Daemon, spätere Phase (Freigabe nötig).
- **conntrack-Flush** bei (Neu-)Konfiguration (Firmware :428-433) — Laufzeit-Reset, Ausführungsphase.
- `udhcpc`-Informationsabruf (:243, laut Firmware-Kommentar nur informativ).
