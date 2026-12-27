# G5TS-Agent: Installation und Rückbau

> ⚠️ **Nur gegen eine Kopie der Firmware getestet, noch nie auf einem echten Gerät.**
> Benutzung auf eigene Gefahr. Vorher Backups (siehe Vorbedingungen) und einen zweiten,
> vom Agenten unabhängigen Zugang zum Gerät sicherstellen.

## Vorbedingungen
1. `manufacture`, `etc_rw` (mit `nv`) und `overlay` sind gesichert, vom Gerät kopiert und per SHA256 geprüft.
2. Ein zweiter Zugang zum Gerät steht, der nicht über den Agenten läuft.
3. Der Weg zu root ist entschieden. Dieses Paket enthält keinen.

## Was das Paket anlegt (alles nur im Overlay)
| Datei | Zweck |
|---|---|
| `/usr/bin/g5ts-agent` | Programm |
| `/etc/init.d/g5ts-agent` | procd-Dienst |
| `/etc/config/g5ts-agent` | Einstellungen, `enabled 0` |
| `/etc/g5ts-agent/` | Adoptionszustand mit Authkey (nur root lesbar) und Installationsmarke |

Nicht berührt: `etc_rw`, `manufacture`, Systempartitionen, vorhandene ZTE-Dateien.

## Installation in Stufen
Paket nach `/tmp` kopieren, SHA256 vergleichen, entpacken, in das Verzeichnis wechseln.
1. `sh install.sh pruefen`
2. `sh install.sh installieren` kopiert nur. Es startet und aktiviert nichts.
3. Payload ansehen, sendet nichts: `/usr/bin/g5ts-agent -source local-ubus -print`
4. In `/etc/config/g5ts-agent` `enabled 1`, `inform_url` und `mac` setzen, `datapath off` lassen.
   `/etc/init.d/g5ts-agent start`, danach in UniFi adoptieren. Protokoll: `logread | grep g5ts-agent`
5. `datapath dry-run` setzen, `/etc/init.d/g5ts-agent reload`, protokollierte Befehle prüfen.
6. `datapath apply` setzen, `reload`, Mobilfunk-Ersatzweg und normales ZTE-Netz prüfen.
7. Erst nach stabilem Betrieb `/etc/init.d/g5ts-agent enable`. Bis dahin ist nach jedem Neustart des
   Geräts alles im Ausgangszustand, der Agent läuft dann nicht.

## Verhalten bei Abstürzen
Bei `datapath apply` läuft der Agent unter einem Wächter (`-guard`). Stürzt der Agent ab, entfernt der Wächter den
Datenpfad sofort. Danach startet procd ihn nach 30 s neu. Beim 6. Absturz in Folge gibt procd auf (mit dem originalen procd
geprüft) und ruft dabei kein `stop` auf. Der Mobilfunk-Ersatzweg ist dann aus, das ZTE-Netz läuft weiter.
Wieder starten: Ursache mit `logread | grep g5ts-agent` klären, dann `/etc/init.d/g5ts-agent start`.
Ein hängender Agent, der nicht abstürzt, wird davon nicht erkannt.

## Rückbau
- Anhalten und Datenpfad entfernen: `/etc/init.d/g5ts-agent stop`
- Vollständig entfernen: `sh uninstall.sh`. Das Gerät in UniFi zusätzlich vergessen lassen.
- Kein Zugang mehr: Gerät stromlos machen. Ohne `enable` startet der Agent nicht wieder.
- Letzter Weg: Factory-Reset (Taste mindestens 5 s). Er löscht das ganze Overlay, also auch alle eigenen
  ZTE-Einstellungen, und setzt ein laufendes System voraus. Am Gerät noch nicht bestätigt.
