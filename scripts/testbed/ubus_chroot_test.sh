#!/bin/sh
# A-002: arm64 agent + original ZTE ubusd/ubus/uci under qemu-user in the testbed copy of the rootfs.
# Runs in private mount, PID and network namespaces (no route anywhere) and cleans up by itself.
# Usage: sudo unshare -m -n -p -f --kill-child sh ubus_chroot_test.sh <rootfs-copy> <agent-arm64> <fakezte-binary>
set -eu
ROOT=$1; AGENT=$2; FAKE=$3; HERE=$(cd "$(dirname "$0")" && pwd)
mount --make-rprivate /
mount --bind "$ROOT" "$ROOT"
mount -t tmpfs tmpfs "$ROOT/tmp"
mkdir -p "$ROOT/tmp/t"
cp "$AGENT" "$ROOT/tmp/t/agent"
mount -t proc proc "$ROOT/proc"
ip link set lo up
ip link add rmnet_data0 mtu 1428 type dummy
mount -t sysfs sysfs "$ROOT/sys"
mkdir -p "$ROOT/var/run/ubus"
chroot "$ROOT" /usr/sbin/ubusd -s /var/run/ubus/ubus.sock & sleep 1
"$FAKE" "$ROOT/tmp/run/ubus/ubus.sock" "$HERE/fakezte/objects.json" & sleep 2
echo "--- ubus list (Original-Client)"; chroot "$ROOT" /usr/bin/ubus list
echo "--- Original-Client"; chroot "$ROOT" /usr/bin/ubus -S -t 5 call zwrt_data get_wwaniface '{"cid":1,"source_module":"web"}'
echo "--- Agent-Payload (mbb)"
chroot "$ROOT" /tmp/t/agent -source local-ubus -ip 10.0.0.2 -print
