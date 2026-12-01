#!/bin/sh
# Starts the local test server, prints the camera list, and stops the server again by its own PID.
set -eu
cd "$(dirname "$0")/.."
mkdir -p .local-state/tmp
if ! grep -q '^PTZ_ENABLED=false' .env.local; then
	echo "refusing to start: .env.local must say PTZ_ENABLED=false so the test server never moves a camera" >&2
	exit 1
fi
listen=$(grep -E '^APP_LISTEN=' .env.local | cut -d= -f2)
CGO_ENABLED=0 go build -o bin/argus ./cmd/argus
./bin/argus -env .env.local > .local-state/tmp/smoke.log 2>&1 &
pid=$!
trap 'kill "$pid" 2>/dev/null || true' EXIT
tries=0
while [ "$tries" -lt 10 ]; do
	if curl -sf "http://${listen:-127.0.0.1:8085}/api/cameras"; then
		echo
		exit 0
	fi
	tries=$((tries + 1))
	sleep 1
done
echo "the local test server did not answer; see .local-state/tmp/smoke.log" >&2
exit 1
