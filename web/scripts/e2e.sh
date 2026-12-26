#!/usr/bin/env bash
# Browser tests against sandboxed mogud and fake backends. No real HOME,
# daemon, credentials or models are used; no browser is downloaded.
#
#   scripts/e2e.sh                       # every e2e/*.spec.mjs
#   scripts/e2e.sh e2e/smoke.spec.mjs    # selected files (multi-spec runs concurrently up to MOGU_E2E_JOBS)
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
	# Most browser steps wait for events, while Chromium rendering/layout is CPU-sensitive.
	# Cap auto concurrency at 6 so frame-rate assertions (e.g. transcript scroll) stay
	# deterministic even under concurrent Go -race builds.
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
		worker.spec.mjs|tools.spec.mjs|journey.spec.mjs|summary.spec.mjs|plugin-actions.spec.mjs|context.spec.mjs|codex-live.spec.mjs|multi-backend.spec.mjs|sidebar.spec.mjs)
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

resolve_path() {
	local p=$1
	[[ -n $p ]] || return 0
	if [[ $p == /* ]]; then
		printf '%s' "$p"
	elif [[ -d $p ]]; then
		(cd "$p" && pwd)
	elif [[ -e $p ]]; then
		printf '%s/%s' "$(cd "$(dirname "$p")" && pwd)" "$(basename "$p")"
	fi
}

# Capture caller-provided prebuilt artifacts and browser server before tests/e2e-env.sh sanitizes env.
browser_ws=${MOGU_BROWSER_WS:-}
prebuilt_mogud=$(resolve_path "${MOGU_PREBUILT_MOGUD:-}")
prebuilt_web_dist=$(resolve_path "${MOGU_PREBUILT_WEB_DIST:-}")
prebuilt_rpc_dist=$(resolve_path "${MOGU_PREBUILT_RPC_DIST:-}")
vite_cache_dir=$(resolve_path "${MOGU_VITE_CACHE_DIR:-}")

# Resolve the browser cache before tests/e2e-env.sh replaces HOME.
export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}"
export PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1

need_rpc=0
if (( ${#args[@]} == 0 )); then
	need_rpc=1
elif (( ${#files[@]} > 1 && jobs > 1 )); then
	if grep -qE 'onSocket|routeRPC|observeRPC|rpc\.mjs' "${files[@]}"; then
		need_rpc=1
	fi
fi

browser_pool_size=0
if [[ -z $browser_ws ]] && (( ${#args[@]} == 0 || ${#files[@]} > 1 )); then
	# Pool up to 2 shared Chromium servers launched in parallel with builds:
	# cuts 27 cold launches to 2 while halving single-compositor contention without
	# oversubscribing SwiftShader/CPU threads on pinned cores.
	if (( jobs >= 4 )); then
		browser_pool_size=2
	else
		browser_pool_size=1
	fi
	if (( ${#files[@]} > 0 && browser_pool_size > ${#files[@]} )); then
		browser_pool_size=${#files[@]}
	fi
fi

# shellcheck source=../../tests/e2e-env.sh
. "$ROOT/tests/e2e-env.sh"
build=$MOGU_E2E
[[ $build == /tmp/mogu-e2e.?????? && $HOME == "$build/home" ]]

browser_pids=()
browser_ws_pool=()
if [[ -n $browser_ws ]]; then
	browser_ws_pool=("$browser_ws")
fi
suite_idx=0
stop_browser() {
	(( ${#browser_pids[@]} )) || return 0
	local pids=("${browser_pids[@]}") i alive pid
	browser_pids=()
	for pid in "${pids[@]}"; do
		kill -TERM "$pid" 2>/dev/null || :
	done
	for (( i = 0; i < 50; i++ )); do
		alive=0
		for pid in "${pids[@]}"; do
			if kill -0 "$pid" 2>/dev/null; then alive=1; break; fi
		done
		(( alive )) || break
		sleep 0.05
	done
	for pid in "${pids[@]}"; do
		if kill -0 "$pid" 2>/dev/null; then
			kill -KILL "$pid" 2>/dev/null || :
		fi
		wait "$pid" 2>/dev/null || :
	done
}
mogu_e2e_stop() { stop_browser; }

build_pids=()
if [[ -n $prebuilt_mogud && -x $prebuilt_mogud ]]; then
	ln "$prebuilt_mogud" "$build/mogud" 2>/dev/null || cp "$prebuilt_mogud" "$build/mogud"
else
	(cd "$ROOT" && go build -o "$build/mogud" ./cmd/mogud) &
	build_pids+=($!)
fi
if [[ -n $prebuilt_web_dist && -f $prebuilt_web_dist/index.html ]]; then
	ln -s "$prebuilt_web_dist" "$build/dist"
else
	(
		cd "$WEB"
		export MOGU_SKIP_GIT_BUILD=1
		[[ -n $vite_cache_dir ]] && export MOGU_VITE_CACHE_DIR="$vite_cache_dir"
		"$NODE_BIN" node_modules/vite/bin/vite.js build --outDir "$build/dist" --emptyOutDir --logLevel warn
	) &
	build_pids+=($!)
fi
if [[ -n $prebuilt_rpc_dist && -f $prebuilt_rpc_dist/index.html ]]; then
	ln -s "$prebuilt_rpc_dist" "$build/rpc-dist"
elif (( need_rpc )); then
	# The RPC fixture is normally built lazily beside dist. Finish it before
	# parallel HTTP servers can race to create it.
	(
		cd "$WEB"
		export MOGU_SKIP_GIT_BUILD=1
		[[ -n $vite_cache_dir ]] && export MOGU_VITE_CACHE_DIR="$vite_cache_dir"
		"$NODE_BIN" --input-type=module -e 'import { rpcDist } from "./e2e/rpc.mjs"; await rpcDist(process.argv[1])' "$build/dist"
	) &
	build_pids+=($!)
fi
for (( i = 0; i < browser_pool_size; i++ )); do
	"$NODE_BIN" "$WEB/e2e/browser-server.mjs" >"$build/browser-$i.ws" 2>"$build/browser-$i.err" &
	browser_pids+=($!)
done

build_status=0
for pid in "${build_pids[@]}"; do
	wait "$pid" || build_status=$?
done
(( build_status == 0 )) || exit "$build_status"

for (( i = 0; i < browser_pool_size; i++ )); do
	ws=
	bpid=${browser_pids[$i]}
	for _ in {1..250}; do
		if [[ -s $build/browser-$i.ws ]]; then
			IFS= read -r ws < "$build/browser-$i.ws" || :
			[[ $ws == ws://* ]] && break
		fi
		if ! kill -0 "$bpid" 2>/dev/null; then
			cat "$build/browser-$i.err" >&2 || :
			exit 1
		fi
		sleep 0.02
	done
	if [[ $ws != ws://* ]]; then
		echo "shared browser server #$i did not report wsEndpoint" >&2
		cat "$build/browser-$i.err" >&2 || :
		exit 1
	fi
	browser_ws_pool+=("$ws")
done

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

# Called as a background job: only the completed build and shared Chromium
# server are shared. Each sandbox gets isolated HOME/state/mogud.
run_suite() {
	. "$ROOT/tests/e2e-env.sh"
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" && $CODEX_HOME == "$MOGU_E2E/codex" ]]
	mogu_e2e_stop() { stop_suite; }
	if [[ -n $browser_ws ]]; then
		export MOGU_BROWSER_WS="$browser_ws"
	fi
	if [[ -n $vite_cache_dir ]]; then
		export MOGU_VITE_CACHE_DIR="$vite_cache_dir"
	fi
	local spec_names=() arg
	for arg in "$@"; do
		case ${arg##*/} in
			*.spec.mjs) spec_names+=("${arg##*/}") ;;
		esac
	done
	local spec_name=${spec_names[0]:-}
	local spec_label
	spec_label=$(IFS=,; echo "${spec_names[*]}")
	echo "e2e sandbox: $MOGU_E2E (${spec_label:-${1##*/}})"
	ln "$build/mogud" "$MOGU_E2E/mogud"
	printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000,"input":["text","image"]},{"id":"fixture-second","contextWindow":200000,"input":["text","image"]}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
	if [[ $spec_name == context.spec.mjs ]]; then
		export MOGU_TEST_CONTEXT=1
	elif [[ $spec_name == multi-backend.spec.mjs || $spec_name == codex-live.spec.mjs ]]; then
		mkdir -m 700 "$CODEX_HOME"
		export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
		printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
		chmod 600 "$MOGU_STATE_DIR/mogud.json"
	fi

	local skip_primary=0
	if (( ${#spec_names[@]} == 1 )) && [[ $spec_name == archive.spec.mjs || $spec_name == file-preview.spec.mjs ]]; then
		skip_primary=1
	fi
	if (( skip_primary )); then
		export MOGU_NO_PRIMARY_DAEMON=1
	else
		mogu_daemon_start
		export MOGU_DAEMON_PID="$_mogu_daemon_pid"
	fi
	export WEB_DIST="$build/dist"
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

is_browser_pid() {
	local bp
	for bp in "${browser_pids[@]}"; do
		[[ $1 == "$bp" ]] && return 0
	done
	return 1
}

cancel() {
	trap '' HUP INT TERM
	local pid
	for pid in $(jobs -pr); do
		is_browser_pid "$pid" && continue
		kill -TERM "$pid" 2>/dev/null || :
	done
	for pid in $(jobs -pr); do
		is_browser_pid "$pid" && continue
		wait "$pid" 2>/dev/null || :
	done
	stop_browser
	exit "$1"
}
trap 'cancel 129' HUP
trap 'cancel 130' INT
trap 'cancel 143' TERM
if (( ${#args[@]} )); then
	# Run multiple selected specs concurrently up to MOGU_E2E_JOBS (each in its
	# own sandbox), and always isolate specs that need fresh projects, install
	# plugins, restart daemons, or customize backend configs.
	if (( ${#files[@]} > 1 && (isolate || jobs > 1) )); then
		status=0
		running=0
		for spec in "${files[@]}"; do
			if (( running == jobs )); then
				wait -n || status=$?
			else
				(( running += 1 ))
			fi
			if (( ${#browser_ws_pool[@]} )); then
				browser_ws=${browser_ws_pool[$((suite_idx % ${#browser_ws_pool[@]}))]}
				suite_idx=$((suite_idx + 1))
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
