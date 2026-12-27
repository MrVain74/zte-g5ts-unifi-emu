#!/bin/bash
# A-006: Was macht der ORIGINALE procd der Firmware, wenn der Dienst immer wieder abstuerzt?
# Laeuft als normaler Benutzer (qemu-user, eigener ubus-Socket in einem Wegwerf-Verzeichnis), kein sudo, kein Netz.
#
# ubusd laesst nur root Objekte anmelden. Deshalb laeuft hier eine KOPIE von ubusd, in der die Benutzerkennung der
# Gegenstelle fest 0 ist (3 Befehle geaendert). procd und ubus sind unveraendert.
#
# ACHTUNG: procd nie mit SIGTERM/SIGINT beenden. Es wuerde "Herunterfahren" beginnen und dabei kill(-1) ausfuehren,
# also alle Prozesse des Benutzers treffen. Dieses Skript beendet es nur mit SIGKILL.
# Aufruf: [PAUSE=30] bash procd_giveup_test.sh <app_rootfs> [Befehl des Dienstes ...]
# PAUSE = Sekunden bis zum Neustart. Standard 2 (Lauf unter 1 Minute), im init-Skript sind es 30.
set -u
PAUSE=${PAUSE:-2}
FW=$(realpath "$1"); shift
[ "$(id -u)" != 0 ] || { echo "bitte ohne root starten"; exit 2; }
T=$(mktemp -d); S=$T/ubus.sock; PIDS=()
end() { for p in "${PIDS[@]}"; do kill -KILL "$p" 2>/dev/null; done; rm -rf "$T"; }
trap end EXIT
python3 -I - "$FW/usr/sbin/ubusd" "$T/ubusd" <<'P'
import sys
b=bytearray(open(sys.argv[1],"rb").read())
for off,old,new in ((0x5d4c,"e03f40b9","00008052"),(0x5d5c,"e04340b9","00008052"),(0x5d6c,"e1c343f8","010080d2")):
    assert b[off:off+4]==bytes.fromhex(old), "andere ubusd-Fassung"
    b[off:off+4]=bytes.fromhex(new)
open(sys.argv[2],"wb").write(b)
P
chmod +x "$T/ubusd"
Q="qemu-aarch64-static -L $FW"
U() { $Q "$FW/usr/bin/ubus" -s "$S" "$@"; }
$Q "$T/ubusd" -s "$S" & PIDS+=($!); sleep 1
$Q "$FW/usr/sbin/procd" -s "$S" -S >"$T/procd.log" 2>&1 & PIDS+=($!); sleep 2
if [ $# -eq 0 ]; then
  printf '#!/bin/sh\necho "$(date +%%s) Start" >>%s/starts\nsleep 1\nkill -9 $$\n' "$T" >"$T/crash"; chmod +x "$T/crash"; set -- "$T/crash"
fi
CMD=$(python3 -I -c 'import json,sys; print(json.dumps({"name":"g5ts-agent","instances":{"instance1":{"command":sys.argv[2:],"respawn":["3600",sys.argv[1],"5"],"term_timeout":25}}}))' "$PAUSE" "$@")
echo "--- Auftrag an procd (respawn 3600 $PAUSE 5): $CMD"
U call service set "$CMD"; T0=$(date +%s)
for _ in $(seq 300); do
  sleep 1; U call service list '{"name":"g5ts-agent"}' >"$T/list"
  grep -q "crash loop" "$T/procd.log" && break
done
echo "--- Starts (Sekunden seit Auftrag)"; [ -f "$T/starts" ] && awk -v t="$T0" '{print NR": +"$1-t" s"}' "$T/starts"
N0=$(wc -l <"$T/starts" 2>/dev/null); W=$((PAUSE*2+5)); sleep $W
echo "--- Meldung von procd"; grep -a "crash loop" "$T/procd.log" || echo "(keine)"
echo "--- $W s nach dem Aufgeben: service list"; U call service list '{"name":"g5ts-agent"}'
N1=$(wc -l <"$T/starts" 2>/dev/null); echo "Starts beim Aufgeben: $N0, $W s spaeter: $N1"
if [ "$N0" = "$N1" ] && grep -aq "crash loop" "$T/procd.log" && ! grep -q '"running": true' "$T/list"; then echo "ERGEBNIS: procd gibt auf und startet den Dienst nicht mehr"; else echo "ERGEBNIS: anders als erwartet"; exit 1; fi
