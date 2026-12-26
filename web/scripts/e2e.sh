#!/usr/bin/env bash
# Browser tests against sandboxed mogud and fake backends. No real HOME,
# daemon, credentials or models are used; no browser is downloaded.
#
#   scripts/e2e.sh                       # every e2e/*.spec.mjs
#   scripts/e2e.sh e2e/smoke.spec.mjs    # selected files (isolated specs run up to MOGU_E2E_JOBS)
#   MOGU_E2E_JOBS=1 scripts/e2e.sh       # limit concurrent sandboxes
#   MOGU_E2E_SHOTS=0 scripts/e2e.sh      # skip optional screenshots
#   MOGU_KEEP_E2E=1 scripts/e2e.sh       # keep successful sandboxes too
#   MOGU_CHROMIUM=/path/to/chrome scripts/e2e.sh
set -euo pipefail
WEB=$(cd "$(dirname "$0")/.." && pwd)
ROOT=$(cd "$WEB/.." && pwd)
if [[ ! ${_MOGU_LOCAL_CPUS:-} =~ ^[1-9][0-9]*$ || $_MOGU_LOCAL_CPUS != "${MOGU_CPUS:-}" ]]; then
	exec bash "$ROOT/tests/local-cpu.sh" bash "$0" "$@"
fi
NODE_BIN=$(command -v node)
shots=${MOGU_E2E_SHOTS:-1}
[[ $shots =~ ^[01]$ ]] || { echo 'MOGU_E2E_SHOTS must be 0 or 1' >&2; exit 2; }
stress=${MOGU_STRESS:-0}
[[ $stress =~ ^[01]$ ]] || { echo 'MOGU_STRESS must be 0 or 1' >&2; exit 2; }
jobs=${MOGU_E2E_JOBS:-}
if [[ -z $jobs ]]; then
	# Most browser steps wait for events. Keep a slot per ~1.3 budgeted CPUs.
	jobs=$(( (MOGU_CPUS * 3 + 3) / 4 ))
	if (( jobs > 6 )); then jobs=6; fi
fi
[[ $jobs =~ ^[1-8]$ ]] || { echo 'MOGU_E2E_JOBS must be 1..8' >&2; exit 2; }
args=()
files=()
options=()
isolate=0
for spec in "$@"; do
	if [[ $spec == --routes ]]; then
		spec="$WEB/e2e/multi-backend.spec.mjs"
	elif [[ $spec == *.spec.mjs && ! -f $spec ]]; then
		if [[ $spec != */* && -f "$WEB/e2e/$spec" ]]; then
			spec="$WEB/e2e/$spec"
		elif [[ $spec == e2e/*.spec.mjs && -f "$WEB/$spec" ]]; then
			spec="$WEB/$spec"
		fi
	fi
	args+=("$spec")
	case ${spec##*/} in
		worker.spec.mjs|tools.spec.mjs|journey.spec.mjs|summary.spec.mjs|plugin-actions.spec.mjs|context.spec.mjs|agy-live.spec.mjs|codex-live.spec.mjs|multi-backend.spec.mjs|sidebar.spec.mjs)
			isolate=1
			files+=("$spec")
			;;
		*.spec.mjs)
			files+=("$spec")
			;;
		*)
			options+=("$spec")
			;;
	esac
done

# Resolve the browser cache before tests/e2e-env.sh replaces HOME.
export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}"
export PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1
# shellcheck source=../../tests/e2e-env.sh
. "$ROOT/tests/e2e-env.sh"
build=$MOGU_E2E
[[ $build == /tmp/mogu-e2e.?????? && $HOME == "$build/home" ]]
(cd "$ROOT" && go build -o "$build/mogud" ./cmd/mogud)
(cd "$WEB" && "$NODE_BIN" node_modules/vite/bin/vite.js build --outDir "$build/dist" --emptyOutDir --logLevel warn)
# The RPC fixture is normally built lazily beside dist. Finish it before
# parallel HTTP servers can race to create it. A single-sandbox run stays lazy.
if (( ( ${#args[@]} == 0 || (isolate && ${#files[@]} > 1) ) && jobs > 1 )); then
	(cd "$WEB" && "$NODE_BIN" --input-type=module -e 'import { rpcDist } from "./e2e/rpc.mjs"; await rpcDist(process.argv[1])' "$build/dist")
fi

stop_suite() {
	local status=0
	if [[ -n ${runner:-} ]]; then
		kill -TERM -- "-$runner" 2>/dev/null || :
		wait "$runner" || :
	fi
	mogu_daemon_stop || status=1
	if [[ -s $MOGU_E2E/restarted.pid ]]; then
		python3 "$ROOT/tests/e2e-stop.py" "$(<"$MOGU_E2E/restarted.pid")" "$MOGU_E2E" - || status=1
	fi
	return "$status"
}

# Called as a background job: only the completed build is shared. In
# particular journey.spec can restart its own daemon without affecting peers.
run_suite() {
	. "$ROOT/tests/e2e-env.sh"
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" && $CODEX_HOME == "$MOGU_E2E/codex" ]]
	mogu_e2e_stop() { stop_suite; }
	local spec_name='' arg
	for arg in "$@"; do
		case ${arg##*/} in
			*.spec.mjs) spec_name=${arg##*/}; break ;;
		esac
	done
	echo "e2e sandbox: $MOGU_E2E (${spec_name:-${1##*/}})"
	ln "$build/mogud" "$MOGU_E2E/mogud"
	printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000,"input":["text","image"]},{"id":"fixture-second","contextWindow":200000,"input":["text","image"]}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
	if [[ $spec_name == context.spec.mjs ]]; then
		export MOGU_TEST_CONTEXT=1
	elif [[ $spec_name == agy-live.spec.mjs ]]; then
		export FAKE_AGY_TRACE_FILE="$MOGU_E2E/agy.jsonl"
		printf '{"backends":[{"id":"agy","driver":"agy","enabled":true,"bin":"%s","root":"%s"}]}\n' "$MOGU_SRC/tests/fake_agy_acp.py" "$HOME/.gemini/antigravity-cli" > "$MOGU_STATE_DIR/mogud.json"
		chmod 600 "$MOGU_STATE_DIR/mogud.json"
	elif [[ $spec_name == multi-backend.spec.mjs || $spec_name == codex-live.spec.mjs ]]; then
		mkdir -m 700 "$CODEX_HOME"
		export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
		printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
		chmod 600 "$MOGU_STATE_DIR/mogud.json"
	fi

	mogu_daemon_start
	{
		IFS= read -r -d '' MOGU_URL
		IFS= read -r -d '' MOGU_TOKEN
		IFS= read -r -d '' MOGU_SOCKET
	} < <("$NODE_BIN" -e 'const d = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8")); if (!d.url || !d.token) process.exit(1); process.stdout.write(`${d.url}\0${d.token}\0${d.socket || ""}\0`)' "$MOGU_STATE_DIR/daemon.json")
	export MOGU_URL MOGU_TOKEN MOGU_SOCKET
	export WEB_DIST="$build/dist" MOGU_DAEMON_PID="$_mogu_daemon_pid"
	if (( stress )); then
		export MOGU_STRESS=1
	fi
	if (( shots )); then
		export SHOT_DIR="$MOGU_E2E/shots"
		mkdir -p "$SHOT_DIR"
	fi

	# Give Node and its spec subprocesses a private process group so a
	# cancellation can stop the test without signalling the daemon by PID.
	set -m
	"$NODE_BIN" --test --test-concurrency=1 "$@" &
	runner=$!
	set +m
	result=0
	wait "$runner" || result=$?
	runner=
	if (( shots )) && [[ $result != 0 || ${MOGU_KEEP_E2E:-0} == 1 ]]; then echo "screenshots: $SHOT_DIR"; fi
	exit "$result"
}

cancel() {
	trap '' INT TERM
	local pid
	for pid in $(jobs -pr); do kill -TERM "$pid" 2>/dev/null || :; done
	wait
	exit "$1"
}
trap 'cancel 129' HUP
trap 'cancel 130' INT
trap 'cancel 143' TERM
if (( ${#args[@]} )); then
	# Suites that need fresh projects, install plugins, restart daemons, or use custom
	# backend configs must not share state with other selected files. Build once and run
	# each file in its own sandbox (codex-live solo, others up to MOGU_E2E_JOBS).
	if (( isolate && ${#files[@]} > 1 )); then
		status=0
		concurrent=()
		for spec in "${files[@]}"; do
			if [[ ${spec##*/} == codex-live.spec.mjs ]]; then
				run_suite "${options[@]}" "$spec" &
				wait "$!" || status=$?
			else
				concurrent+=("$spec")
			fi
		done
		running=0
		for spec in "${concurrent[@]}"; do
			if (( running == jobs )); then
				wait -n || status=$?
			else
				(( running += 1 ))
			fi
			run_suite "${options[@]}" "$spec" &
		done
		while (( running > 0 )); do
			wait -n || status=$?
			running=$(( running - 1 ))
		done
		exit "$status"
	fi
	run_suite "${args[@]}" &
	wait "$!"
	exit
fi

# shellcheck source=e2e-schedule.sh
. "$WEB/scripts/e2e-schedule.sh"
