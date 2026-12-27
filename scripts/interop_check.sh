#!/usr/bin/env bash
# Cross-implementation interop check between the Go agent and the proven Python reference
# (uhg/inform.py). Proves both directions for every (gcm, compress) combination:
#   Go-encode  -> Python-decode   (Python can read what the Go agent sends to the UX7)
#   Python-encode -> Go-decode    (the Go agent can read UX7 replies, which the reference handles)
#
# Usage: GW=~/unifi-hotspot-gateway AGENT=~/g5ts-native-agent scripts/interop_check.sh
set -euo pipefail
AGENT="${AGENT:-$HOME/g5ts-native-agent}"
GW="${GW:-$HOME/unifi-hotspot-gateway}"
PY="$GW/.venv/bin/python"; [ -x "$PY" ] || PY=python3
KEY="ba86f2bbe107c7c57eb5f2690775c712"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT

for gcm in true false; do
  for comp in true false; do
    # --- Go -> Python ---
    ( cd "$AGENT" && go run ./cmd/interop-enc -gcm=$gcm -compress=$comp ) > "$tmp/go.bin"
    ( cd "$GW" && "$PY" - "$tmp/go.bin" "$KEY" <<'PY'
import sys; sys.path.insert(0,".")
from uhg import inform
data=open(sys.argv[1],"rb").read()
assert inform.decode(data, sys.argv[2]).payload == b'{"interop":"go->py","n":7}', "payload mismatch"
PY
    ) && echo "OK  go->py   gcm=$gcm compress=$comp"

    # --- Python -> Go ---
    ( cd "$GW" && "$PY" - "$tmp/py.bin" "$KEY" "$gcm" "$comp" <<'PY'
import sys; sys.path.insert(0,".")
from uhg import inform
pkt=inform.encode(b'{"interop":"py->go","n":9}', "74:ac:b9:aa:bb:01", sys.argv[2],
                  gcm=(sys.argv[3]=="true"), compress=(sys.argv[4]=="true"))
open(sys.argv[1],"wb").write(pkt)
PY
    )
    ( cd "$AGENT" && go run ./cmd/interop-dec "$tmp/py.bin" ) >/dev/null && echo "OK  py->go   gcm=$gcm compress=$comp"
  done
done
echo "ALL INTEROP CHECKS PASSED"
