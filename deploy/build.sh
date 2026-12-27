#!/bin/bash
# Baut das Paket reproduzierbar nach dist/. Installiert nichts.
set -euo pipefail
cd "$(dirname "$0")/.."
V=${1:?Version angeben, z. B. 0.3.0}; N=g5ts-agent_${V}_aarch64
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
mkdir -p "$W/$N" dist
cp -r deploy/files deploy/install.sh deploy/uninstall.sh deploy/ANLEITUNG.md "$W/$N/"
mkdir -p "$W/$N/files/usr/bin"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o "$W/$N/files/usr/bin/g5ts-agent" ./cmd/g5ts-agent
find "$W/$N" -type d -exec chmod 755 {} +; find "$W/$N" -type f -exec chmod 644 {} +
chmod 755 "$W/$N"/*.sh "$W/$N/files/usr/bin/g5ts-agent" "$W/$N/files/etc/init.d/g5ts-agent"
(cd "$W/$N" && find . -type f ! -name MANIFEST.sha256 | sort | xargs sha256sum >MANIFEST.sha256)
tar -C "$W" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner --format=ustar -cf - "$N" | gzip -9n >"dist/$N.tar.gz"
(cd dist && sha256sum "$N.tar.gz" | tee "$N.tar.gz.sha256"); tar tvzf "dist/$N.tar.gz"
