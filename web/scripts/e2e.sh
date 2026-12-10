#!/usr/bin/env bash
# Browser end-to-end tests of Mogu Web against a sandboxed mogud driven by
# the fake Pi (../tests/fake_rpc.py). Nothing touches the real HOME, agent
# directory, daemon, credentials or models; no browser is downloaded.
#
#   scripts/e2e.sh                       # every e2e/*.spec.mjs
#   scripts/e2e.sh e2e/smoke.spec.mjs    # some files
#   MOGU_CHROMIUM=/path/to/chrome scripts/e2e.sh   # another browser binary
#
# Screenshots and logs stay in the sandbox directory printed at the start.
set -euo pipefail
WEB=$(cd "$(dirname "$0")/.." && pwd)
ROOT=$(cd "$WEB/.." && pwd)
NODE_BIN=$(command -v node)
# Resolve the browser cache before tests/e2e-env.sh replaces HOME.
export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}"
export PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1
# The Worker fixtures need the fake pi-ui bridge; it only adds one
# extension command, so every spec runs with it.
export MOGU_TEST_BRIDGE="${MOGU_TEST_BRIDGE:-worker}"

# shellcheck source=../../tests/e2e-env.sh
. "$ROOT/tests/e2e-env.sh"
echo "e2e sandbox: $MOGU_E2E"

(cd "$ROOT" && go build -o "$MOGU_E2E/mogud" ./cmd/mogud)
(cd "$WEB" && "$NODE_BIN" node_modules/vite/bin/vite.js build --outDir "$MOGU_E2E/dist" --emptyOutDir --logLevel warn)

daemon=""
cleanup() {
	if [ -n "$daemon" ] && kill -0 "$daemon" 2>/dev/null; then
		kill -TERM "$daemon" 2>/dev/null || true
		wait "$daemon" 2>/dev/null || true
	fi
	# A spec may restart the sandbox daemon (journey.spec.mjs): stop that one too.
	local pid
	pid=$(sed -n 's/.*"pid": *\([0-9]*\).*/\1/p' "$MOGU_STATE_DIR/daemon.json" 2>/dev/null || true)
	if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null && grep -q "$MOGU_E2E/mogud" "/proc/$pid/cmdline" 2>/dev/null; then
		kill -TERM "$pid" 2>/dev/null || true
		for _ in $(seq 1 50); do
			kill -0 "$pid" 2>/dev/null || break
			sleep 0.1
		done
	fi
}
trap cleanup EXIT INT TERM

(cd "$MOGU_E2E/proj" && exec "$MOGU_E2E/mogud" --listen 127.0.0.1:0 --pi "$ROOT/tests/fake_rpc.py" --no-plan-usage) \
	>"$MOGU_E2E/daemon.out" 2>"$MOGU_E2E/daemon.err" &
daemon=$!
for _ in $(seq 1 50); do
	[ -s "$MOGU_STATE_DIR/daemon.json" ] && break
	sleep 0.1
done
if [ ! -s "$MOGU_STATE_DIR/daemon.json" ]; then
	cat "$MOGU_E2E/daemon.err" >&2
	exit 1
fi

MOGU_URL=$("$NODE_BIN" -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1])).url)' "$MOGU_STATE_DIR/daemon.json")
MOGU_TOKEN=$("$NODE_BIN" -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1])).token)' "$MOGU_STATE_DIR/daemon.json")
MOGU_SOCKET=$("$NODE_BIN" -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1])).socket || "")' "$MOGU_STATE_DIR/daemon.json")
export MOGU_URL MOGU_TOKEN MOGU_SOCKET
export WEB_DIST="$MOGU_E2E/dist" SHOT_DIR="$MOGU_E2E/shots" MOGU_DAEMON_PID="$daemon"
mkdir -p "$SHOT_DIR"

if [ $# -gt 0 ]; then
	files=("$@")
else
	files=()
	for f in "$WEB"/e2e/*.spec.mjs; do files+=("$f"); done
fi
status=0
"$NODE_BIN" --test --test-concurrency=1 "${files[@]}" || status=$?
echo "screenshots: $SHOT_DIR"
exit $status
