#!/usr/bin/env bash
# End-to-end UI test: the real app in Wails server mode (bin/svst-server, fresh lab
# config) driven by headless Chromium (the lab's Playwright image) against the lab.
# Screenshots go to $SHOTS (default bin/ui-shots). Needs: make -C lab up, docker.
set -euo pipefail
cd "$(dirname "$0")/.."

PORT=${PORT:-34115}
SHOTS=${SHOTS:-bin/ui-shots}
IMAGE=${IMAGE:-svst-lab/webrtc:pw1.66.1}

cfg=$(mktemp -d)
log=$(mktemp)
server=""
cleanup() {
  [ -n "$server" ] && kill "$server" 2>/dev/null && wait "$server" 2>/dev/null || true
  rm -rf "$cfg" "$log"
}
trap cleanup EXIT

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  docker compose -f lab/compose.yaml --profile clients build webrtc
fi

mkdir -p "$SHOTS"
WAILS_SERVER_PORT=$PORT ./bin/svst-server -config "$cfg" >"$log" 2>&1 &
server=$!
for _ in $(seq 50); do
  curl -sf -o /dev/null "http://localhost:$PORT/" && break
  sleep 0.2
done
curl -sf -o /dev/null "http://localhost:$PORT/" || { echo "svst-server did not start:"; cat "$log"; exit 1; }

# Rootless Docker maps the container's root to us; rootful Docker needs our IDs so the
# screenshots are ours.
user=()
docker info --format '{{.SecurityOptions}}' | grep -q rootless || user=(--user "$(id -u):$(id -g)" -e HOME=/tmp)

# The image has Playwright in /app/node_modules; run our script from /app/e2e.
docker run --rm --network host --ipc host "${user[@]}" \
  -e SVST_URL="http://localhost:$PORT" -e SHOTS=/shots -e A11Y_STRICT="${A11Y_STRICT:-}" \
  -v "$PWD/frontend/e2e:/app/e2e:ro" -v "$PWD/$SHOTS:/shots" \
  --entrypoint bun "$IMAGE" e2e/ui-test.ts && status=0 || status=$?
echo "screenshots: $SHOTS/"
exit $status
