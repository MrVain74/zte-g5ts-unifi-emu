#!/bin/bash
# A-003: end-to-end test of the GRE datapath in throw-away namespaces.
#
#   lanc --- ux7 ===(GRE over br-lan)=== zte --- inet (8.8.8.8)
#                       zlan ------------/
#
# zte carries a simulated fw3 (FORWARD DROP), mwan3-like rules with marks and a blackhole, and
# a ZTE LAN client. The agent under test runs in zte with -datapath apply.
# Usage: sudo unshare -m -n -p -f --kill-child bash datapath_netns_test.sh <agent> <mockctl> <objects.json> [firmware-rootfs]
# With a firmware rootfs the agent uses the original aarch64 ip tool of the ZTE firmware (qemu-user).
set -u
AGENT=$1; CTL=$2; OBJ=$3; FW=${4:-}; SCEN=${5:-}; SCRIPTS=$(cd "$(dirname "$0")" && pwd)
[ "$$" -lt 10 ] || { echo "must run as init of a private PID namespace (see usage)"; exit 2; }
mount --make-rprivate /
mount -t proc proc /proc
mount -t tmpfs tmpfs /run
mkdir -p /run/netns /run/t
T=/run/t; FAILS=0
cp "$OBJ" $T/obj.json
ok()   { echo "PASS  $1"; }
bad()  { echo "FAIL  $1"; FAILS=$((FAILS+1)); }
check(){ local n=$1; shift; if "$@" >$T/out 2>&1; then ok "$n"; else bad "$n"; sed 's/^/      /' $T/out | tail -5; fi; }
deny() { local n=$1; shift; if "$@" >$T/out 2>&1; then bad "$n"; else ok "$n"; fi; }
Z="ip netns exec zte"; U="ip netns exec ux7"; L="ip netns exec lanc"; C="ip netns exec zlan"; I="ip netns exec inet"

for n in zte ux7 lanc zlan inet; do ip netns add $n; ip -n $n link set lo up; done
wire() { ip link add "$2" netns "$1" type veth peer name "$4" netns "$3"; ip -n "$1" link set "$2" up; ip -n "$3" link set "$4" up; }
wire zte lan0 ux7 lan0; wire zte lan1 zlan eth0; wire zte rmnet_data0 inet cell; wire ux7 lan2 lanc eth0
ip -n zte link add br-lan type bridge; ip -n zte link set lan0 master br-lan; ip -n zte link set lan1 master br-lan
ip -n zte link set br-lan up
ip -n zte addr add 192.168.1.50/24 dev br-lan;  ip -n ux7 addr add 192.168.1.1/24 dev lan0
ip -n zlan addr add 192.168.1.60/24 dev eth0;   ip -n zlan route add default via 192.168.1.50
ip -n ux7 addr add 192.168.2.1/24 dev lan2;     ip -n lanc addr add 192.168.2.10/24 dev eth0
ip -n lanc route add default via 192.168.2.1
ip -n zte link set rmnet_data0 mtu 1428; ip -n inet link set cell mtu 1428
ip -n zte addr add 10.20.30.40/28 dev rmnet_data0; ip -n inet addr add 10.20.30.41/28 dev cell
ip -n zte route add default via 10.20.30.41 dev rmnet_data0
ip -n inet addr add 8.8.8.8/32 dev lo

# --- ZTE side: fw3 + mwan3 simulation
fw3() { $Z sh -e <<'S'
iptables -F; iptables -t nat -F; iptables -t mangle -F
iptables -P FORWARD DROP
iptables -N zone_fwd 2>/dev/null || true; iptables -F zone_fwd
iptables -A zone_fwd -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
iptables -A zone_fwd -i br-lan -o rmnet_data0 -j ACCEPT
iptables -A FORWARD -j zone_fwd
iptables -A FORWARD -j REJECT
iptables -A INPUT -i rmnet_data0 -m conntrack --ctstate NEW -j REJECT
iptables -t nat -A POSTROUTING -o rmnet_data0 -j MASQUERADE
# hostile marks: everything from an unknown interface or towards the UX7 hits the blackhole rule
iptables -t mangle -A PREROUTING ! -i br-lan -j MARK --set-xmark 0x3d00/0x3f00
iptables -t mangle -A PREROUTING -i rmnet_data0 -j MARK --set-xmark 0x100/0x3f00
iptables -t mangle -A OUTPUT -p gre -j MARK --set-xmark 0x3d00/0x3f00
S
}
$Z sysctl -qw net.ipv4.ip_forward=1
fw3
ip -n zte route add table 1 default via 10.20.30.41 dev rmnet_data0
ip -n zte route add table 1 192.168.1.0/24 dev br-lan
ip -n zte rule add pref 1001 iif rmnet_data0 lookup 1
ip -n zte rule add pref 2001 fwmark 0x100/0x3f00 lookup 1
ip -n zte rule add pref 2061 fwmark 0x3d00/0x3f00 blackhole
state() { $Z sh -c 'for t in filter nat mangle; do iptables -t $t -S; done; ip rule; ip route show table all | grep -v "^broadcast\|^local\|^multicast\|^anycast\|fe80\|^ff00"; ip -o addr show dev rmnet_data0 scope global; ip -o link show dev rmnet_data0; ip -br link; sysctl net.ipv4.ip_forward'; }

# --- UX7 side
$U sysctl -qw net.ipv4.ip_forward=1
ip -n ux7 tunnel add gre9 mode gre local 192.168.1.1 remote 192.168.1.50 ttl 255
ip -n ux7 addr add 100.127.125.129/31 dev gre9; ip -n ux7 link set gre9 mtu 1476 up
ip -n ux7 route add default via 100.127.125.128 dev gre9
$U iptables -t nat -A POSTROUTING -o gre9 -j MASQUERADE
$U "$CTL" 192.168.1.1:8080 100.127.125.128 255.255.255.254 2>$T/ctl.log &

# --- internet: a web server that answers with the client address, and a 3 MB file
mkdir $T/www; head -c 3000000 /dev/urandom >$T/www/big; (cd $T/www && exec $I python3 -m http.server --bind 8.8.8.8 80) >$T/web.log 2>&1 &
mkdir $T/admin; (cd $T/admin && exec $Z python3 -m http.server --bind 0.0.0.0 8088) >/dev/null 2>&1 &

# --- ubus stand-in, answers from obj.json (the original client was tested in A-002)
mkdir $T/bin
cat >$T/bin/ubus <<'S'
#!/usr/bin/python3
import json,sys
a=sys.argv; i=a.index("call"); o=json.load(open("/run/t/obj.json"))
try: print(json.dumps(o[a[i+1]][a[i+2]]))
except KeyError: sys.exit(4)
S
if [ -n "$FW" ]; then
  # qemu-user passes only link/addr/route netlink messages; rules and tunnels use the host tool
  cat >$T/bin/ip <<S
#!/bin/sh
case " \$* " in *" rule "*|*" tunnel "*) exec /usr/sbin/ip "\$@";; esac
exec qemu-aarch64-static -0 ip -L $FW $FW/sbin/ip.iproute2 "\$@"
S
  chmod +x $T/bin/ip
fi
chmod +x $T/bin/ubus
echo "Werkzeuge des Agenten: $(PATH=$T/bin:$PATH sh -c 'ip -V'), $(iptables -V)"
sleep 1

dl()   { "$@" curl -s -m 15 -o $T/dl http://8.8.8.8/big && cmp -s $T/dl $T/www/big; }
start(){ PATH=$T/bin:$PATH $Z "$AGENT" -source local-ubus -inform-url http://192.168.1.1:8080/inform -state $T/state.json "$@" >>$T/agent.log 2>&1 & AP=$!; }
wait_for(){ for _ in $(seq 70); do "$@" >/dev/null 2>&1 && return 0; sleep .5; done; return 1; }
up()   { ip -n zte link show ugre1; }
down() { ! up; }
clean(){ state >$T/now; diff $T/before $T/now; }

state >$T/before
check "Ausgangslage: ZTE-LAN-Client kommt ins Internet" dl $C
deny  "Ausgangslage: UX7-Client kommt nicht ins Internet" $L ping -c1 -W1 8.8.8.8

echo "== Trockenlauf"
start -datapath dry-run
check "Trockenlauf nennt die Befehle" wait_for grep -q "ip tunnel add ugre1" $T/agent.log
check "Trockenlauf aendert nichts" clean
kill $AP; wait $AP 2>/dev/null

echo "== Aufbau durch Adoption"
start -datapath apply
if wait_for up; then ok "Tunnel steht nach Provisionierung"; else bad "Tunnel steht nicht, Abbruch"; tail -25 $T/agent.log; cat $T/ctl.log; exit 1; fi
sleep 2
check "Ping UX7 -> Tunnel-IP" $U ping -c2 -W1 100.127.125.128
check "Ping UX7-Client -> Internet durch GRE" $L ping -c2 -W1 8.8.8.8
check "3 MB Download UX7-Client durch GRE (MSS/MTU)" dl $L
check "Quelladresse im Internet ist die Zell-IP" sh -c "tail -1 $T/web.log | grep -q '^10.20.30.40 '"
check "ZTE-LAN-Client weiterhin online" dl $C
deny  "ZTE-Dienste durch den Tunnel nicht erreichbar" $U curl -s -m 2 http://100.127.125.128:8088/
deny  "Internet kommt nicht ungefragt in den Tunnel" $I ping -c1 -W1 100.127.125.129
check "MSS-Regel hat gegriffen" sh -c "$Z iptables -t mangle -L G5TS_MSS -vnx | awk '/TCPMSS/{s+=\$1} END{exit !(s>0)}'"
check "Haupttabelle, Zell-Interface unveraendert" sh -c "ip -n zte route show table main >$T/m; ! grep -q ugre1 $T/m && ip -n zte -4 addr show dev rmnet_data0 | grep -q 10.20.30.40/28"
N=$(grep -c "datapath: ip\|datapath: iptables" $T/agent.log); sleep 4
check "Ruhezustand: keine weiteren Aenderungen" test "$N" = "$(grep -c "datapath: ip\|datapath: iptables" $T/agent.log)"

if [ "$SCEN" = a006 ]; then . "$SCRIPTS/a006_scenarios.sh"; echo "FEHLER: $FAILS"; exit $FAILS; fi

echo "== Stoerungen"
fw3; check "Firewall-Reload: Regeln wieder da" wait_for sh -c "$Z iptables -C FORWARD -j G5TS_FWD && $Z iptables -t nat -C POSTROUTING -j G5TS_POST"
check "danach Internet fuer UX7-Client" wait_for $L ping -c1 -W1 8.8.8.8
ip -n zte link del ugre1; check "Tunnel geloescht: wird neu gebaut" wait_for $L ping -c1 -W1 8.8.8.8
ip -n zte addr del 10.20.30.40/28 dev rmnet_data0; ip -n zte addr add 10.20.30.45/28 dev rmnet_data0
ip -n zte route replace default via 10.20.30.41 dev rmnet_data0; ip -n zte route replace table 1 default via 10.20.30.41 dev rmnet_data0
sed -i 's/10\.20\.30\.40/10.20.30.45/' $T/obj.json
check "neue Zell-IP uebernommen" wait_for sh -c "$Z iptables -t nat -S G5TS_POST | grep -q 10.20.30.45"
check "danach Download durch GRE" dl $L
state | grep -v "ugre1\|G5TS\|proto 213" >$T/x
sed -i 's/ipv4_ipv6_connected/disconnected/' $T/obj.json
check "Mobilfunk getrennt: Datenpfad abgebaut" wait_for down
sed -i 's/"disconnected"/"ipv4_ipv6_connected"/' $T/obj.json
check "Mobilfunk zurueck: Datenpfad wieder da" wait_for $L ping -c1 -W1 8.8.8.8

echo "== Absturz, Neustart, Ende"
state >/dev/null; kill -9 $AP; wait $AP 2>/dev/null
check "Nach kill -9 laeuft der Tunnel weiter" $L ping -c1 -W1 8.8.8.8
start -datapath apply
check "Neustart uebernimmt den Bestand" wait_for sh -c "tail -3 $T/agent.log | grep -q status=connected"
check "danach Internet fuer UX7-Client" $L ping -c1 -W1 8.8.8.8
kill $AP; wait $AP 2>/dev/null
# expected state: as at the beginning, with the new cellular address
sed -i 's/10\.20\.30\.40/10.20.30.45/' $T/before
check "SIGTERM: kein Rest, Zustand wie vorher" clean
start -datapath apply; wait_for up; kill -9 $AP; wait $AP 2>/dev/null
check "-datapath-down nach Absturz" $Z "$AGENT" -datapath-down
check "kein Rest" clean
start -datapath apply; wait_for up; $U curl -s http://192.168.1.1:8080/forget
check "Controller vergisst das Geraet: Abbau" wait_for down
kill $AP; wait $AP 2>/dev/null; check "kein Rest" clean
check "ZTE-LAN-Client am Ende online" dl $C

echo "== Protokoll des Agenten (Auszug)"; grep "datapath" $T/agent.log | cut -c1-200 | awk '!s[$0]++' | sed -n '1,75p'
echo "FEHLER: $FAILS"; exit $FAILS
