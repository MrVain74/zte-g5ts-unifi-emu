#!/bin/bash
# Builds the test programs, runs datapath_netns_test.sh in private namespaces and proves that
# the network configuration of the host is the same before and after.
# Optional arguments: firmware rootfs ("" = none), to use the original ip tool of the ZTE firmware;
# scenario "a006" (conntrack flush by mwan3, crash guard) instead of the full A-003 run.
set -eu
cd "$(dirname "$0")/../.."
B=$(mktemp -d); trap 'rm -rf "$B"' EXIT
go build -o "$B/agent" ./cmd/g5ts-agent; go build -o "$B/mockctl" ./scripts/testbed/mockctl
host() { ip -br link; ip -br addr; ip rule; ip -6 rule; ip route show table all; sudo iptables-save | grep -v '^#' | sed 's/\[[0-9:]*\]//'; sysctl net.ipv4.ip_forward; ip netns; lsmod | awk '{print $1}' | sort; }
host >"$B/h1" 2>/dev/null
R=0; sudo unshare -m -n -p -f --kill-child bash scripts/testbed/datapath_netns_test.sh "$B/agent" "$B/mockctl" scripts/testbed/fakezte/objects.json "${1:-}" "${2:-}" || R=$?
host >"$B/h2" 2>/dev/null
if diff "$B/h1" "$B/h2"; then echo "PASS  Netzkonfiguration des Hosts unveraendert"; else echo "FAIL  Host-Zustand hat sich geaendert"; R=1; fi
exit $R
