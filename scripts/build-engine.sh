#!/bin/sh
# Builds the video engine (go2rtc v1.9.15) with the fix in patches/, which stops it crashing when a recording
# request ends. Usage: scripts/build-engine.sh OUTPUT [GOOS GOARCH]
# Example for this machine:   scripts/build-engine.sh bin/go2rtc
# Example for a Linux arm64 hub: scripts/build-engine.sh bin/go2rtc-linux-arm64 linux arm64
# The engine's source must already be in Go's module cache (go mod download github.com/AlexxIT/go2rtc@v1.9.15).
set -eu
version=v1.9.15
here=$(cd "$(dirname "$0")/.." && pwd)
out=$1
case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
src="$(go env GOMODCACHE)/github.com/!alexx!i!t/go2rtc@$version"
[ -d "$src" ] || { echo "the engine's source is not in Go's module cache: $src" >&2; exit 1; }
work=$(mktemp -d)
trap 'chmod -R u+w "$work" 2>/dev/null; rm -rf "$work"' EXIT
cp -R "$src/." "$work/"
chmod -R u+w "$work"
patch -s -d "$work" -p1 < "$here/patches/go2rtc-v1.9.15-writebuffer.patch"
cd "$work"
if [ $# -ge 3 ]; then
	export GOOS=$2 GOARCH=$3
fi
CGO_ENABLED=0 GOFLAGS=-mod=mod go build -trimpath -buildvcs=false -o "$out" .
echo "built $out"
