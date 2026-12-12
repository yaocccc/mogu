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
[[ $HOME == /tmp/mogu-e2e.* && $CODEX_HOME == "$MOGU_E2E/codex" ]]
echo "e2e sandbox: $MOGU_E2E"
# The ordinary Pi fixture and the handoff fixture expose different native models.
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000,"input":["text","image"]},{"id":"fixture-second","contextWindow":200000,"input":["text","image"]}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
run_routes_after=false
if [[ $# == 0 ]]; then run_routes_after=true; fi
if [[ ${1:-} == --routes || ${1:-} == *e2e/multi-backend.spec.mjs ]]; then
  [[ $# == 1 ]] || { echo 'Run the multi-backend suite in its own sandbox.' >&2; exit 2; }
  set -- "$WEB/e2e/multi-backend.spec.mjs"
  mkdir -m 700 "$CODEX_HOME"
  export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
  printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}],"defaultBackend":"cx"}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
  chmod 600 "$MOGU_STATE_DIR/mogud.json"
fi

(cd "$ROOT" && go build -o "$MOGU_E2E/mogud" ./cmd/mogud)
(cd "$WEB" && "$NODE_BIN" node_modules/vite/bin/vite.js build --outDir "$MOGU_E2E/dist" --emptyOutDir --logLevel warn)

cleanup() {
	local status=$?
	trap - EXIT
	mogu_daemon_stop || status=1
	if [[ -s $MOGU_E2E/restarted.pid ]]; then
		python3 "$ROOT/tests/e2e-stop.py" "$(<"$MOGU_E2E/restarted.pid")" "$MOGU_E2E" - || status=1
	fi
	exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mogu_daemon_start
daemon=$_mogu_daemon_pid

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
	for f in "$WEB"/e2e/*.spec.mjs; do
		[[ $f == "$WEB/e2e/multi-backend.spec.mjs" ]] || files+=("$f")
	done
fi
status=0
"$NODE_BIN" --test --test-concurrency=1 "${files[@]}" || status=$?
echo "screenshots: $SHOT_DIR"
if $run_routes_after; then bash "$WEB/scripts/e2e.sh" --routes || status=$?; fi
exit $status
