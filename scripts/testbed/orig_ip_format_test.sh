#!/bin/bash
# Prüft, ob das originale ip (ss200127) die Zustände so ausgibt, wie der Agent sie liest.
# qemu-user reicht RTM_GETRULE nicht durch, daher Regeln per Datei: ip monitor file
set -u
FW=$1; O() { qemu-aarch64-static -0 ip -L $FW $FW/sbin/ip.iproute2 "$@"; }
mount --make-rprivate /; mount -t tmpfs tmpfs /run; ip link set lo up
ip link add rmnet_data0 mtu 1428 type dummy; ip link set rmnet_data0 up; ip addr add 10.20.30.40/28 dev rmnet_data0
ip rule add pref 500 from 192.168.1.50 to 192.168.1.1 lookup main proto 213
ip rule add pref 510 from all iif ugre1 lookup 300 proto 213
ip rule add pref 520 from all to 100.127.125.128/31 lookup 300 proto 213
ip tunnel add ugre1 mode gre remote 192.168.1.1 local 192.168.1.50 ttl 255
ip addr add 100.127.125.128/31 dev ugre1 noprefixroute; ip link set ugre1 mtu 1476 up
ip route add table 300 default via 10.20.30.41 dev rmnet_data0 proto 213 onlink
ip route add table 300 100.127.125.128/31 dev ugre1 proto 213
ip route add table 300 unreachable default proto 213 metric 4000000000
python3 - <<'P'
import socket,struct
s=socket.socket(16,3,0); s.bind((0,0))
s.send(struct.pack("IHHII",28,34,0x301,1,0)+struct.pack("BBBBBBBBI",2,0,0,0,0,0,0,0,0))
f=open("/run/rules","wb"); done=False
while not done:
    d=s.recv(65536); o=0
    while o<len(d):
        l,t=struct.unpack_from("IH",d,o)
        if t==3: done=True; break
        f.write(d[o:o+l]+b"\0"*(-l%4)); o+=(l+3)&~3
P
for c in "monitor file /run/rules" "-4 rule show" "-d link show dev ugre1" "-4 -o addr show dev ugre1" "-4 -o addr show dev rmnet_data0" "-4 route show table 300"; do
  echo "--- original: ip $c"; O $c | cat -A | cut -c1-200; echo "--- dev host: ip $c"; ip $c 2>&1 | cat -A | cut -c1-200
done
