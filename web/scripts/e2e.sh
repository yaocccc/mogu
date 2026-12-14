#!/usr/bin/env bash
# Browser tests against sandboxed mogud and fake backends. No real HOME,
# daemon, credentials or models are used; no browser is downloaded.
#
#   scripts/e2e.sh                       # every e2e/*.spec.mjs
#   scripts/e2e.sh e2e/smoke.spec.mjs    # selected files, serially
#   MOGU_E2E_JOBS=1 scripts/e2e.sh       # limit concurrent sandboxes
#   MOGU_CHROMIUM=/path/to/chrome scripts/e2e.sh
set -euo pipefail
WEB=$(cd "$(dirname "$0")/.." && pwd)
ROOT=$(cd "$WEB/.." && pwd)
NODE_BIN=$(command -v node)
jobs=${MOGU_E2E_JOBS:-4}
[[ $jobs =~ ^[1-8]$ ]] || { echo 'MOGU_E2E_JOBS must be 1..8' >&2; exit 2; }
for spec in "$@"; do
	if [[ $spec == --routes || $spec == *e2e/multi-backend.spec.mjs ]]; then
		[[ $# == 1 ]] || { echo 'Run the multi-backend suite in its own sandbox.' >&2; exit 2; }
		set -- "$WEB/e2e/multi-backend.spec.mjs"
	fi
done

# Resolve the browser cache before tests/e2e-env.sh replaces HOME.
export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}"
export PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1
export MOGU_TEST_BRIDGE="${MOGU_TEST_BRIDGE:-worker}"
# shellcheck source=../../tests/e2e-env.sh
. "$ROOT/tests/e2e-env.sh"
build=$MOGU_E2E
(cd "$ROOT" && go build -o "$build/mogud" ./cmd/mogud)
(cd "$WEB" && "$NODE_BIN" node_modules/vite/bin/vite.js build --outDir "$build/dist" --emptyOutDir --logLevel warn)
# The RPC fixture is normally built lazily beside dist. Finish it before
# parallel HTTP servers can race to create it. A focused run stays lazy.
if (( $# == 0 && jobs > 1 )); then
	(cd "$WEB" && "$NODE_BIN" --input-type=module -e 'import { rpcDist } from "./e2e/rpc.mjs"; await rpcDist(process.argv[1])' "$build/dist")
fi

cleanup() {
	local status=$?
	trap - EXIT
	trap '' INT TERM
	if [[ -n ${runner:-} ]]; then
		kill -TERM -- "-$runner" 2>/dev/null || :
		wait "$runner" || :
	fi
	mogu_daemon_stop || status=1
	if [[ -s $MOGU_E2E/restarted.pid ]]; then
		python3 "$ROOT/tests/e2e-stop.py" "$(<"$MOGU_E2E/restarted.pid")" "$MOGU_E2E" - || status=1
	fi
	exit "$status"
}

# Called as a background job: only the completed build is shared. In
# particular journey.spec can restart its own daemon without affecting peers.
run_suite() {
	. "$ROOT/tests/e2e-env.sh"
	[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]]
	echo "e2e sandbox: $MOGU_E2E (${1##*/})"
	ln "$build/mogud" "$MOGU_E2E/mogud"
	printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000,"input":["text","image"]},{"id":"fixture-second","contextWindow":200000,"input":["text","image"]}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
	if [[ $1 == "$WEB/e2e/multi-backend.spec.mjs" ]]; then
		mkdir -m 700 "$CODEX_HOME"
		export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
		printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}],"defaultBackend":"cx"}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
		chmod 600 "$MOGU_STATE_DIR/mogud.json"
	fi

	trap cleanup EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	mogu_daemon_start
	MOGU_URL=$("$NODE_BIN" -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1])).url)' "$MOGU_STATE_DIR/daemon.json")
	MOGU_TOKEN=$("$NODE_BIN" -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1])).token)' "$MOGU_STATE_DIR/daemon.json")
	MOGU_SOCKET=$("$NODE_BIN" -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1])).socket || "")' "$MOGU_STATE_DIR/daemon.json")
	export MOGU_URL MOGU_TOKEN MOGU_SOCKET
	export WEB_DIST="$build/dist" SHOT_DIR="$MOGU_E2E/shots" MOGU_DAEMON_PID="$_mogu_daemon_pid"
	mkdir -p "$SHOT_DIR"

	# Give Node and its spec subprocesses a private process group so a
	# cancellation can stop the test without signalling the daemon by PID.
	set -m
	"$NODE_BIN" --test --test-concurrency=1 "$@" &
	runner=$!
	set +m
	result=0
	wait "$runner" || result=$?
	runner=
	echo "screenshots: $SHOT_DIR"
	exit "$result"
}

cancel() {
	trap '' INT TERM
	local pid
	for pid in $(jobs -pr); do kill -TERM "$pid" 2>/dev/null || :; done
	wait
	exit "$1"
}
trap 'cancel 130' INT
trap 'cancel 143' TERM
if (( $# )); then
	run_suite "$@" &
	wait "$!"
	exit
fi

# Start the two longest suites early, then refill each free slot immediately.
long=()
rest=()
for spec in "$WEB"/e2e/*.spec.mjs; do
	case ${spec##*/} in
		sidebar.spec.mjs|transcript.spec.mjs) long+=("$spec") ;;
		*) rest+=("$spec") ;;
	esac
done
status=0
running=0
for spec in "${long[@]}" "${rest[@]}"; do
	if (( running == jobs )); then
		wait -n || status=$?
	else
		(( running += 1 ))
	fi
	run_suite "$spec" &
done
while (( running > 0 )); do
	wait -n || status=$?
	running=$(( running - 1 ))
done
exit "$status"
