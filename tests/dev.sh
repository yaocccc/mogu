#!/usr/bin/env bash
# Run from the repository root on Linux. Never take daemon or client flags.
set -euo pipefail
[[ $# == 0 ]] || { echo "Usage: make dev" >&2; exit 2; }
. tests/e2e-env.sh
[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]]
unset MOGU_TEST_BRIDGE

cleanup() {
	trap '' HUP INT TERM
	# Use Bash's job table, not an unverified (possibly recycled) PID.
	if kill -TERM %../mogu 2>/dev/null; then wait %../mogu 2>/dev/null || :; fi
	mogu_daemon_stop
	rm -rf -- "$MOGU_E2E"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

echo 'Building Mogu for a temporary project with simulated Pi (no model calls).'
go build -o "$MOGU_E2E/" ./cmd/mogud ./cmd/mogu
export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
cd "$MOGU_E2E/proj"
../mogud init --backend pi
../mogud doctor
if ! mogu_daemon_start; then
	echo 'Could not start the isolated daemon. Check Linux pidfd support and Python 3.9+.' >&2
	exit 1
fi
../mogu --check >/dev/null

if [[ -t 0 && -t 1 ]]; then
	echo 'Press Enter to create the temporary project. Try sending hello. Use /quit to exit and discard it.'
	# Keep terminal input but let wait be interrupted by a signal to this script.
	../mogu <&0 &
	wait "$!"
else
	echo 'Daemon connection OK. Run make dev in a terminal to open the TUI.'
fi
