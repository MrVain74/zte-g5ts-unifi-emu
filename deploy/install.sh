#!/bin/sh
# Installiert den G5TS-Agenten NUR in das Overlay. Startet und aktiviert nichts.
#   sh install.sh pruefen       nur Pruefungen, schreibt nichts Bleibendes
#   sh install.sh installieren  kopiert die Dateien
# Beruehrt weder etc_rw noch manufacture, Systempartitionen oder ZTE-Konfiguration.
set -eu
cd "$(dirname "$0")"
FILES="usr/bin/g5ts-agent etc/init.d/g5ts-agent etc/config/g5ts-agent"
UP=/overlay/upper
die() { echo "ABBRUCH: $*" >&2; exit 1; }
MODE=${1:-}
case "$MODE" in pruefen|installieren) ;; *) die "Aufruf: sh install.sh pruefen|installieren";; esac

[ "$(id -u)" = 0 ] || die "root noetig"
[ "$(uname -m)" = aarch64 ] || die "falsche Architektur $(uname -m)"
sha256sum -c MANIFEST.sha256 >/dev/null || die "Pruefsummen des Pakets stimmen nicht"
awk '$2=="/" && $3=="overlay" {f=1} END {exit !f}' /proc/mounts || die "/ ist kein Overlay"
awk '$2=="/overlay" {f=1} END {exit !f}' /proc/mounts || die "/overlay ist nicht eingehaengt"
[ -d $UP ] || die "$UP fehlt"
# Praktische Probe: was nach / geschrieben wird, muss im Overlay liegen.
P=/etc/.g5ts-probe.$$
trap 'rm -f $P' EXIT
echo probe >$P && [ -f $UP$P ] || die "Schreibzugriffe landen nicht in $UP"
rm -f $P
for f in $FILES; do
	[ ! -L "/$f" ] || die "/$f ist ein symbolischer Link"
	[ ! -e "/$f" ] || [ -e /etc/g5ts-agent/installiert ] || die "/$f gehoert nicht zu diesem Paket"
done
NEED=$(( $(wc -c <files/usr/bin/g5ts-agent) / 1024 * 2 + 1024 ))
FREE=$(df -Pk /overlay | awk 'NR==2 {print $4}')
[ "$FREE" -ge "$NEED" ] || die "zu wenig Platz im Overlay: $FREE KB frei, $NEED KB noetig"
echo "Pruefungen bestanden ($FREE KB frei, $NEED KB verlangt)."
[ "$MODE" = installieren ] || exit 0

if [ -x /etc/init.d/g5ts-agent ]; then /etc/init.d/g5ts-agent stop || true; fi
mkdir -p /etc/g5ts-agent; chmod 700 /etc/g5ts-agent
: >/etc/g5ts-agent/installiert
for f in $FILES; do
	case "$f" in
	etc/config/*) [ -e "/$f" ] && { echo "behalten: /$f"; continue; }; m=600;;
	*) m=755;;
	esac
	cp "files/$f" "/$f.neu"; chmod $m "/$f.neu"; mv "/$f.neu" "/$f"
	cmp -s "files/$f" "/$f" && [ -f "$UP/$f" ] || die "/$f nicht korrekt im Overlay, bitte uninstall.sh ausfuehren"
	echo "installiert: /$f"
done
sync
echo "Fertig. Der Dienst ist weder gestartet noch aktiviert. Weiter mit ANLEITUNG.md."
