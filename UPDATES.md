# Umgang mit UniFi-Updates

Dieses Projekt lässt den ZTE G5TS gegenüber einem echten UniFi-Controller als
"U5G Max" erscheinen (siehe Haupt-README). Der Controller bietet deshalb
gelegentlich Updates für dieses (in Wirklichkeit nicht vorhandene) Gerät an.
Diese Tabelle hält fest, wie wir damit umgehen — und warum.

## Die drei Update-Typen

| Update-Typ | Risiko fürs echte G5TS | Nutzen für bekannte Bugs | Umgang |
|---|---|---|---|
| **U5G-Max-Geräte-Firmware** (z. B. "8.0.4 → 8.1.0") | **keins** — siehe unten | **keiner** | Ablehnen ("Abbrechen"), unkritisch falls versehentlich bestätigt |
| **UniFi Network Application** (die Controller-Software, z. B. 10.6.111) | gering | **hier liegt der Hebel** für controller-seitige Bugs (z. B. das rote WAN2) | Changelog vor dem Einspielen gezielt nach Stichworten durchsuchen (siehe unten); bei Treffer bevorzugt updaten |
| **UniFi OS** (Betriebssystem der Konsole selbst) | gering | ggf. Voraussetzung für neuere Network-Versionen | Changelog kurz prüfen, dann normal einspielen |

## Warum Geräte-Firmware-Updates ungefährlich sind

Unser Agent behandelt einen `upgrade`-Befehl vom Controller als reinen No-Op:

```go
// internal/agent/agent.go
case "upgrade":
    a.logf("controller requested firmware upgrade -> ignored (nothing is flashed)")
```

Es wird **nichts heruntergeladen und nichts geflasht**. Ein "Fortfahren" im
UniFi-UI hätte also keine Auswirkung auf den echten G5TS — der Controller
denkt lediglich, ein Update sei angestoßen, und bleibt ggf. in einem
"Aktualisiere..."-Zustand hängen, bis er einen Timeout erreicht.

Das macht ein solches Update aber auch **nutzlos** für echte Controller-seitige
Bugs (z. B. den NetworkConf-Sanitizer, der bestimmte 5G/LTE-Felder ablehnt
und WAN2 dauerhaft rot zeigt): Eine Geräte-Firmware ändert nichts an der
Validierungslogik des Controllers. Deshalb lehnen wir solche Updates ab —
nicht aus Angst vor einem Schaden, sondern weil sie nichts bringen.

## Worauf bei Network-/OS-Updates zu achten ist

Vor dem Einspielen eines UniFi-Network- oder UniFi-OS-Updates lohnt sich ein
kurzer Blick in den offiziellen Changelog (community.ui.com/releases) auf
folgende Stichworte:

- `5G`, `LTE`, `WAN`
- `NetworkConf`, `schema`, `validation`
- `adoption`, `inform`

Enthält der Changelog einen Treffer, ist das ein Kandidat dafür, unser
bekanntes rotes-WAN2-Problem zu beheben — dann updaten und live
nachprüfen. Ohne Treffer: regulär wie gewohnt updaten (Network-/OS-Updates
sind an sich unkritisch), nur eben ohne besondere Erwartung an eine Fix-Wirkung.

## Praktischer Ablauf

1. Update-Hinweis im UniFi-UI erscheint.
2. Gerätetyp prüfen: betrifft es das emulierte U5G-Max-Gerät (G5TS) oder die
   Controller-Software/-OS selbst?
3. Bei Geräte-Firmware: ablehnen.
4. Bei Network-/OS-Update: offizielle Release-Notes auf die obigen Stichworte
   prüfen, dann entscheiden.
