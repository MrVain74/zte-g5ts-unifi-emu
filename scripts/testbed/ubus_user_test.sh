#!/bin/bash
# A-006: wie ubus_chroot_test.sh (A-002), aber als normaler Benutzer ohne sudo/chroot.
# Original: ubus-Client und Bibliotheken. ubusd ist eine Kopie mit fester Benutzerkennung 0 (siehe procd_giveup_test.sh).
# Aufruf: bash ubus_user_test.sh <app_rootfs> <agent-arm64> <fakezte>
set -u
FW=$(realpath "$1"); AG=$(realpath "$2"); FK=$(realpath "$3"); HERE=$(cd "$(dirname "$0")" && pwd)
T=$(mktemp -d); PIDS=(); trap 'kill -KILL "${PIDS[@]}" 2>/dev/null; rm -rf "$T"' EXIT
python3 -I - "$FW/usr/sbin/ubusd" "$T/ubusd" <<"P"
import sys
b=bytearray(open(sys.argv[1],"rb").read())
for off,old,new in ((0x5d4c,"e03f40b9","00008052"),(0x5d5c,"e04340b9","00008052"),(0x5d6c,"e1c343f8","010080d2")):
    assert b[off:off+4]==bytes.fromhex(old); b[off:off+4]=bytes.fromhex(new)
open(sys.argv[2],"wb").write(b)
P
chmod +x "$T/ubusd"; mkdir "$T/bin"; Q="qemu-aarch64-static -L $FW"
printf "#!/bin/sh\nexec $Q $FW/usr/bin/ubus -s $T/u.sock \"\$@\"\n" >"$T/bin/ubus"; chmod +x "$T/bin/ubus"
$Q "$T/ubusd" -s "$T/u.sock" & PIDS+=($!); sleep 1
"$FK" "$T/u.sock" "$HERE/fakezte/objects.json" 2>"$T/fk.log" & PIDS+=($!); sleep 1
sha256sum "$FW/usr/bin/ubus" "$FW/usr/sbin/ubusd" | sed "s#$FW##"
echo "--- ubus list (Original-Client)"; "$T/bin/ubus" list
echo "--- Original-Client: get_wwaniface"; "$T/bin/ubus" -S -t 5 call zwrt_data get_wwaniface "{\"cid\":1,\"source_module\":\"web\"}"
echo "--- Agent-Payload (arm64 unter qemu-user)"; PATH=$T/bin:$PATH qemu-aarch64-static "$AG" -source local-ubus -ip 10.0.0.2 -print; R=$?
echo "--- Aufrufe, die der Testserver ueber den Bus erhalten hat"; sed "s/^[0-9/]* [0-9:]* //" "$T/fk.log"
exit $R
