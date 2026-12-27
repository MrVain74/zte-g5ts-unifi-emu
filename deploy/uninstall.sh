#!/bin/sh
# Entfernt den G5TS-Agenten vollstaendig: Dienst, Datenpfad, Dateien und Adoptionszustand.
# Fasst nur eigene Dateien an.
set -u
[ "$(id -u)" = 0 ] || { echo "ABBRUCH: root noetig" >&2; exit 1; }
if [ -x /etc/init.d/g5ts-agent ]; then
	/etc/init.d/g5ts-agent disable
	/etc/init.d/g5ts-agent stop
fi
R=0
if [ -x /usr/bin/g5ts-agent ]; then
	/usr/bin/g5ts-agent -datapath-down || { echo "WARNUNG: Datenpfad nicht vollstaendig entfernt, ein Neustart entfernt den Rest" >&2; R=1; }
fi
rm -f /usr/bin/g5ts-agent /etc/init.d/g5ts-agent /etc/config/g5ts-agent \
	/etc/g5ts-agent/state.json /etc/g5ts-agent/installiert
[ ! -d /etc/g5ts-agent ] || rmdir /etc/g5ts-agent || R=1
sync
for f in /usr/bin/g5ts-agent /etc/init.d/g5ts-agent /etc/config/g5ts-agent /etc/g5ts-agent /etc/rc.d/S99g5ts-agent /etc/rc.d/K10g5ts-agent; do
	[ ! -e "$f" ] && [ ! -L "$f" ] || { echo "noch vorhanden: $f" >&2; R=1; }
done
[ $R = 0 ] && echo "Vollstaendig entfernt."
exit $R
