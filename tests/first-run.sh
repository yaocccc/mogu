#!/usr/bin/env bash
# Linux: build once (or reuse prebuilt binaries), then run the quick start with clean state for each setup.
set -euo pipefail
cd "$(dirname "$0")/.."
# Capture optional prebuilt artifacts in local vars before e2e-env.sh sanitizes exported env.
prebuilt_mogud=${MOGU_PREBUILT_MOGUD:-}
prebuilt_mogu=${MOGU_PREBUILT_MOGU:-}
prebuilt_probe=${MOGU_PREBUILT_PROBE:-}
. tests/e2e-env.sh
[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]]
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
bin="$MOGU_E2E/bin"
mkdir -m 700 "$bin"

build_pids=()
if [[ -n $prebuilt_mogud && -f $prebuilt_mogud && -x $prebuilt_mogud && -n $prebuilt_mogu && -f $prebuilt_mogu && -x $prebuilt_mogu ]]; then
	ln -s "$prebuilt_mogud" "$bin/mogud"
	ln -s "$prebuilt_mogu" "$bin/mogu"
else
	bash tests/local-cpu.sh go build -o "$bin/" ./cmd/mogud ./cmd/mogu &
	build_pids+=("$!")
fi
if [[ -n $prebuilt_probe && -f $prebuilt_probe && -x $prebuilt_probe ]]; then
	ln -s "$prebuilt_probe" "$bin/probe"
else
	bash tests/local-cpu.sh go build -o "$bin/probe" ./cmd/mogud/testdata/native-wire.go &
	build_pids+=("$!")
fi
build_status=0
for pid in "${build_pids[@]}"; do
	wait "$pid" || build_status=$?
done
if (( build_status != 0 )); then
	exit "$build_status"
fi

ln -s "$MOGU_SRC/internal/daemon/testdata/handoff_pi.py" "$bin/pi"
ln -s "$MOGU_SRC/tests/fake_codex_app_server.py" "$bin/codex"
ln -s "$MOGU_SRC/tests/fake_agy_acp.py" "$bin/agy"
ln -s "$(command -v python3)" "$bin/python3"
ln -s "$(command -v sleep)" "$bin/sleep"

first_run() (
    . tests/e2e-env.sh
    [[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" && $MOGU_STATE_DIR == "$MOGU_E2E/state" && $CODEX_HOME == "$MOGU_E2E/codex" ]]
    # All CLIs are discoverable: a missing single-backend config must not
    # accidentally pass by falling back to automatic discovery.
    mkdir -m 700 -p "$CODEX_HOME" "$HOME/.gemini/antigravity-cli"
    printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
    ln -s "$bin/mogud" "$MOGU_E2E/mogud"
    rmdir "$MOGU_STATE_DIR"
    export PATH="$bin" PI_BIN="$bin/pi"
    echo "First run: --backend $*"
    mogud init --backend "$1"
    [[ -s $MOGU_STATE_DIR/mogud.json ]]
    mogud doctor --json | python3 -c '
import json, sys
d = json.load(sys.stdin)
if not d["ok"] or "defaultBackend" in d or [b["id"] for b in d["backends"] if b["available"]] != sys.argv[1].split(","):
    sys.exit("Unexpected doctor report: " + str(d))
' "$1"
    [[ ! -e $MOGU_STATE_DIR/daemon.json && ! -e $MOGU_STATE_DIR/token && ! -e $MOGU_STATE_DIR/sessions ]]
    mogu_daemon_start
    mogu --check | python3 -m json.tool >/dev/null
    probe first-run "$1"
    mogu_daemon_stop
    [[ ! -e $MOGU_STATE_DIR/daemon.json && ! -e $MOGU_STATE_DIR/daemon.sock ]]
)

pids=()
labels=()
logs=()

stop_cases() {
    local pid
    for pid in "${pids[@]}"; do
        kill -TERM "$pid" 2>/dev/null || :
    done
    for pid in "${pids[@]}"; do
        wait "$pid" 2>/dev/null || :
    done
}
mogu_e2e_stop() { stop_cases; }

run_case() {
    local idx=${#pids[@]}
    local log="$MOGU_E2E/first-run-$idx.log"
    labels+=("$*")
    logs+=("$log")
    first_run "$@" >"$log" 2>&1 &
    pids+=("$!")
}

run_case pi
run_case codex
run_case agy
run_case codex,pi

status=0
for i in "${!pids[@]}"; do
    rc=0
    wait "${pids[i]}" || rc=$?
    cat "${logs[i]}"
    if (( rc != 0 )); then
        echo "First run failed (exit $rc): --backend ${labels[i]}" >&2
        status=$rc
    fi
done
pids=()
exit "$status"
