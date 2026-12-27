# zte-g5ts-unifi-emu

Ein eigenständiger, in Go geschriebener UniFi-Inform-Agent für den **ZTE G5TS 5G CPE-Router**
(Mobilfunk-Provider-Branding z. B. als "ZTE Blade" o. ä.). Der Agent lässt den G5TS so bei
einer **echten UniFi-Konsole** (getestet: UniFi Express 7, UniFi OS 5.2.x) adoptieren, wie es
ein originales **Ubiquiti U5G Max** täte — inklusive echtem GRE-Failover-Datenpfad für
Mobilfunk-Internet als Backup-WAN.

> **Status (Stand 26.12.2026):** Auf Firmware **B09** erfolgreich getestet. Vollständiger
> Adoptions-Flow (Inform-Protokoll, AES-GCM-Verschlüsselung, Authkey-Wechsel) funktioniert
> gegen eine reale UniFi-Konsole. Der GRE-Tunnel kommt **auf beiden Seiten** hoch und
> transportiert nachweislich echten Internetverkehr über die Mobilfunkverbindung des G5TS
> (verifiziert per Ping durch den Tunnel zum offenen Internet, 0 % Paketverlust). Ein
> bekannter, nicht von uns verursachter Anzeigefehler bleibt offen (siehe unten).

## Was das hier ist — und was nicht

- **Ist:** ein reiner Software-Client (Inform-Protokoll-Implementierung + optionaler
  Datenpfad-Aufbau), der auf dem Gerät läuft und sich bei einem UniFi-Controller meldet.
  Kein Root-Exploit, keine Firmware-Modifikation nötig, um den Agenten selbst zu betreiben.
- **Ist nicht:** eine Methode, ZTE-Geräte zu "cracken" oder Lizenzbeschränkungen zu umgehen.
  Root-Zugriff auf das eigene Gerät (nötig, um den Agenten überhaupt *draufzubekommen* und
  testweise laufen zu lassen) ist ein **separates** Thema, siehe nächster Abschnitt.

## Danksagung / verwendete Fremd-Werkzeuge

Der Root-Zugriff auf unser eigenes G5TS-Testgerät zum Aufspielen/Testen des Agenten erfolgte
über das hervorragende Analyse-Werkzeug von **Marius Angelmann**:

➡️ https://github.com/mariusangelmann/zte-g5ts-privilege-escalation

Der Root-Zugang ist **nicht Teil dieses Repos** — er wird über das separate Upstream-Projekt
hergestellt (Link oben). Dort liegen Exploit und Haftungsausschluss. Wir haben **bestätigt,
dass sein Exploit auch auf Firmware B09 funktioniert** (sein Originalbericht bezog sich auf B07).

## Technischer Hintergrund

Der Agent ist aus einer Python-Referenzimplementierung (`unifi-hotspot-gateway`, ein
Forschungsprojekt zur Emulation eines UniFi-Mobilfunk-Gateways) nach Go portiert, mit
eigenen Erweiterungen für den G5TS:

| Go-Paket | Inhalt |
|---|---|
| `internal/inform` | TNBU-Paketcodec, AES-CBC/GCM, zlib — das eigentliche Inform-Protokoll |
| `internal/kv` | mgmt_cfg/system_cfg Key=Value-Parser |
| `internal/mapper` | ZTE-eigene Statusfelder → UniFi-"mbb"-Mobilfunk-Block |
| `internal/payload` | vollständiger Inform-Payload-Aufbau |
| `internal/agent` | Adoptions-Zustandsautomat (pending → adopting → connected) |
| `internal/ztesource` | Datenquelle: SIM-Status, Firmware-Fixtures, später ubus-Live-Daten |
| `internal/datapath` | GRE-Tunnel + Policy-Routing + NAT/Firewall für den Failover-Datenpfad |
| `internal/statestore` | persistiert den Adoptions-Authkey über Neustarts hinweg |

Details zu Architektur, Inform-Protokoll und Datenpfad stehen direkt im Code der jeweiligen
`internal/`-Pakete (siehe Tabelle oben) und in `deploy/ANLEITUNG.md`.

### 464XLAT/CLAT-Erkennung (IPv6-only Mobilfunk-Uplink)

Viele moderne Mobilfunknetze (auch das hier getestete) vergeben dem Modem **nur eine
IPv6-Adresse**; IPv4 läuft intern über 464XLAT/CLAT. `internal/ztesource/wan.go` erkennt das
automatisch (synthetisches `v4-<iface>`-Interface) und zieht daraus die richtige
IPv4-Adresse für den UniFi-Mobilfunk-Status — ganz ohne manuelle Konfiguration.

### Bekanntes offenes Problem: WAN-Status bleibt rot

Trotz voll funktionsfähigem Tunnel zeigt die UniFi-Oberfläche die 5G-WAN-Verbindung aktuell
als getrennt (rot) an. Nach eingehender Analyse (UX7-Server-Logs) ist die wahrscheinlichste
Ursache ein **Validierungs-Bug im aktuellen UniFi-Network-Build** (10.6.111 / UniFi OS 5.2.17):
Der Controller lehnt eine Gruppe 5G/LTE-spezifischer `NetworkConf`-Felder
(`wan_5g_index`, `lan_tunnel_wan_device`, `wanMagicEnabled` u. a.) mit
`WARN sanitize - Invalid key exists in NetworkConf payload` ab — obwohl exakt dasselbe Feld
in einem anderen Referenzprojekt auf einer anderen Controller-Version nachweislich korrekt
gesetzt wird. Die UniFi Express 7 hat aktuell noch kein UniFi-OS-6.0-Build (Voraussetzung für
UniFi Network 11), es ist daher noch nicht testbar, ob eine neuere Version das behebt.

Siehe auch [UPDATES.md](UPDATES.md) für unsere Policy zum Umgang mit UniFi-Updates
(Geräte-Firmware vs. Controller-Software) im Zusammenhang mit diesem Bug.

## Schnellstart (Entwicklung/Test)

```bash
go test ./...
go vet ./...

# Statisches Zielbinary für den G5TS (aarch64):
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags=-s -o g5ts-agent-arm64 ./cmd/g5ts-agent

# Trockentest ohne Netzwerk:
go run ./cmd/g5ts-agent -print

# Gegen eine echte UniFi-Konsole (sendet Daten!):
go run ./cmd/g5ts-agent -inform-url http://<ux7-ip>:8080/inform -mac <frei-waehlbare-mac> \
    -state ~/.g5ts-agent-state.json
```

Weitere Betriebsarten (LAN/WAN-Inform-Modus, Datenpfad-Modi, Geräte-Paketierung) sind in
den jeweiligen Modul-READMEs sowie in `deploy/ANLEITUNG.md` beschrieben.

## Datenschutz

Geräte-/SIM-Kennungen (IMEI, ICCID, IMSI, MSISDN, MAC, Seriennummer) werden in Status-Dateien
standardmäßig maskiert (`<redacted>`) und nur auf ausdrücklichen Wunsch
(`-status-include-ids`) im Klartext gespeichert. Siehe `cmd/g5ts-agent/status.go`.

## Rechtliches / Sicherheitshinweis

Dieses Projekt ist Ergebnis eigener Sicherheitsforschung an **eigener Hardware**. Es wurde
keine ZTE-Firmware verändert, dekompiliert und weiterverbreitet oder gegen Lizenzbedingungen
verstoßen — der Agent ist eigener, unabhängig geschriebener Code, der ein öffentlich
dokumentiertes Netzwerkprotokoll implementiert. Nutzung nur am eigenen Gerät, auf eigenes
Risiko. Der Root-Zugriffs-Teil liegt im separaten Upstream-Projekt (Link oben) und hat dort
seinen eigenen Haftungsausschluss.

## Lizenz

Eigener Code: siehe [`LICENSE`](LICENSE). Der separate Root-Zugang (Upstream) hat seine eigene
Lizenz — siehe dortiges Repo.
