#!/bin/bash
# A-004: Installation und Rueckbau in einer Wegwerf-Ueberlagerung der entpackten Firmware (qemu-user,
# originale busybox/rc.common). Die Firmware-Kopie ist nur die lesbare unterste Schicht.
# Aufruf: sudo unshare -m -n -p -f --kill-child bash package_test.sh <app_rootfs> <paket.tar.gz>
set -u
FW=$(realpath "$1"); PKG=$(realpath "$2"); FAILS=0
[ "$$" -lt 10 ] || { echo "nur als Init eines eigenen PID-Namespace"; exit 2; }
mount --make-rprivate /; mount -t proc proc /proc; mount -t tmpfs tmpfs /run
T=/run/t; mkdir -p $T/ov $T/r; mount -t tmpfs tmpfs $T/ov; mkdir $T/ov/upper $T/ov/work
mount -t overlay overlay -o lowerdir="$FW",upperdir=$T/ov/upper,workdir=$T/ov/work $T/r
mount --rbind $T/ov $T/r/overlay; mount -t proc proc $T/r/proc; mount -t tmpfs tmpfs $T/r/tmp
mkdir -p $T/r/dev; mount --bind /dev $T/r/dev; ip link set lo up
R() { chroot $T/r /bin/sh -c "$1"; }
ok()   { echo "PASS  $1"; }
bad()  { echo "FAIL  $1"; FAILS=$((FAILS+1)); }
check(){ local n=$1; shift; if "$@" >$T/out 2>&1; then ok "$n"; else bad "$n"; tail -8 $T/out | sed 's/^/      /'; fi; }
deny() { local n=$1 want=$2; shift 2; if "$@" >$T/out 2>&1 || ! grep -q "$want" $T/out; then bad "$n"; tail -4 $T/out; else ok "$n"; fi; }
# Dateien, Links und Loeschmarken im Overlay, dazu die Gesamtsicht aller Verzeichnisse mit Rechten.
# (Leere Verzeichnishuellen im Overlay entstehen bei jedem Schreibzugriff und aendern nichts.)
snap() { (cd $T/ov/upper && find . -mindepth 1 ! -type d ! -path ./tmp\* | sort); (cd $T/r && find etc usr sbin bin lib -type d -printf 'dir %p %m %U:%G\n' | sort); }
R "mkdir -p /tmp/run /tmp/lock /tmp/state" ; snap >$T/s0
tar xzf "$PKG" -C $T/r/tmp; D=/tmp/$(basename "$PKG" .tar.gz)

check "pruefen laeuft durch" R "sh $D/install.sh pruefen"
snap | diff $T/s0 - >$T/out && ok "pruefen hinterlaesst nichts" || { bad "pruefen hinterlaesst etwas"; cat $T/out; }
R "cp $D/files/etc/config/g5ts-agent /tmp/c; echo x >>$D/files/etc/config/g5ts-agent"
deny "veraendertes Paket wird abgelehnt" "Pruefsummen" R "sh $D/install.sh installieren"
R "cp /tmp/c $D/files/etc/config/g5ts-agent; echo fremd >/usr/bin/g5ts-agent"
deny "fremde Datei wird nicht ueberschrieben" "gehoert nicht" R "sh $D/install.sh installieren"
R "rm /usr/bin/g5ts-agent"
umount -l $T/r/overlay
deny "ohne /overlay wird abgelehnt" "/overlay" R "sh $D/install.sh installieren"
mount --rbind $T/ov $T/r/overlay
snap | diff $T/s0 - >$T/out && ok "Ablehnungen hinterlassen nichts" || { bad "Rest nach Ablehnung"; cat $T/out; }

check "installieren" R "sh $D/install.sh installieren"
echo "--- neu im Overlay:"; snap | diff $T/s0 - | sed -n 's/^> /      /p'
check "nicht aktiviert" sh -c "! ls $T/r/etc/rc.d | grep -q g5ts"
check "Rechte: Konfiguration 600, Zustand 700" sh -c "[ \$(stat -c %a $T/r/etc/config/g5ts-agent) = 600 ] && [ \$(stat -c %a $T/r/etc/g5ts-agent) = 700 ]"
check "Programm laeuft unter der Firmware" R "/usr/bin/g5ts-agent -source sim -ip 10.0.0.2 -print | grep -q UMBBE630"
R "PROCD_DEBUG=1 /etc/init.d/g5ts-agent start" >$T/o1 2>&1; grep -q "nicht freigegeben" $T/o1 && ! grep -q '"command"' $T/o1 && ok "startet ohne Freigabe nicht" || { bad "Start ohne Freigabe"; cat $T/o1; }
R "uci set g5ts-agent.main.enabled=1; uci commit g5ts-agent"
R "PROCD_DEBUG=1 /etc/init.d/g5ts-agent start" >$T/o1 2>&1; grep -q "mac fehlt" $T/o1 && ok "startet ohne MAC nicht" || { bad "Start ohne MAC"; cat $T/o1; }
R "uci set g5ts-agent.main.mac=02:00:00:00:00:01; uci set g5ts-agent.main.inform_url=http://192.168.1.1:8080/inform; uci set g5ts-agent.main.gre_remote=192.168.1.1; uci commit g5ts-agent"
R "PROCD_DEBUG=1 /etc/init.d/g5ts-agent start" >$T/o1 2>&1
echo "--- procd-Auftrag:"; grep '"command"' $T/o1 | head -1 | cut -c1-600
grep -q '"-datapath", *"off", *"-gre-remote", *"192.168.1.1"' $T/o1 && grep -q 'term_timeout' $T/o1 && ok "procd-Auftrag korrekt" || { bad "procd-Auftrag"; cat $T/o1; }
R "/etc/init.d/g5ts-agent enable; echo '{}' >/etc/g5ts-agent/state.json"
check "enable legt genau zwei Links an" sh -c "[ \$(ls $T/r/etc/rc.d | grep -c g5ts) = 2 ]"
check "erneutes Installieren behaelt die Einstellungen" sh -c "chroot $T/r /bin/sh $D/install.sh installieren && grep -q 02:00:00:00:00:01 $T/r/etc/config/g5ts-agent"
R "sh $D/uninstall.sh" >$T/o2 2>&1; tail -3 $T/o2 | cut -c1-220
snap | diff $T/s0 - >$T/out && ok "Rueckbau: Overlay wie vorher" || { bad "Rest nach Rueckbau"; cat $T/out; }
echo "FEHLER: $FAILS"; exit $FAILS
