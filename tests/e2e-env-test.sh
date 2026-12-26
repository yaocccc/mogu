#!/usr/bin/env bash
# Run from any directory in a dedicated shell.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
cd "$MOGU_SRC"
# Exercise EXIT in fresh shells: a child must never remove its parent's sandbox.
check_exit() {
	local mode=$1 status=0 root
	root=$(MOGU_KEEP_E2E=0 bash -euc '
		. tests/e2e-env.sh
		echo "$MOGU_E2E"
		if [[ $1 == term ]]; then
			mogu_daemon_start
			echo "$_mogu_daemon_pid" > "$MOGU_E2E/child.txt"
			kill -TERM "$BASHPID"
		fi
		touch "$MOGU_E2E/mogud" "$MOGU_E2E/daemon.err"
		case $1 in
			fail) exit 7 ;;
			keep) MOGU_KEEP_E2E=1 ;;
			stop_failed) mogu_e2e_stop() { return 1; } ;;
		esac
	' bash "$mode") || status=$?
	[[ $root == /tmp/mogu-e2e.?????? && $root != "$MOGU_E2E" && -d $MOGU_E2E ]]
	[[ $status == "$2" ]]
	if [[ $mode == success ]]; then
		[[ ! -e $root ]]
		return
	fi
	[[ -f $root/daemon.err ]]
	if [[ $mode == term ]]; then
		[[ ! -d /proc/$(<"$root/child.txt") ]]
	fi
	if [[ $mode == keep || $mode == stop_failed ]]; then
		[[ -d $root/state && -f $root/mogud ]]
	else
		[[ ! -e $root/state && ! -e $root/mogud ]]
	fi
	rm -rf -- "$root"
}
# Same prerequisite as the documented interactive helper: bin/mogud is built.
[[ -x bin/mogud ]]
check_exit success 0
check_exit fail 7
check_exit term 143
check_exit keep 0
check_exit stop_failed 1

for flags in '--agent-dir /tmp' '--pi pi' '--listen :0' '-- --help' \
	"--backend-bin pi=$PI_BIN" "--backend-root=pi=$PI_CODING_AGENT_DIR" '--backend-arg pi=--no-extensions' \
	"--no-plan-usage --backend-bin=pi=$PI_BIN"; do
	read -ra args <<< "$flags"
	if mogu_daemon_start "${args[@]}"; then exit 1; fi
done
# Unsupported pidfd/procfs must fail before spawning any daemon.
python3() { return 1; }
if mogu_daemon_start; then exit 1; fi
unset -f python3
[[ -z ${_mogu_daemon_pid:-} && ! -e $MOGU_STATE_DIR/daemon.json ]]
mogu_daemon_start --no-plan-usage
# Verify MOGU_BROWSER_WS is whitelisted while arbitrary vars are stripped,
# and valid absolute GOCACHE/GOMODCACHE are reused without invoking go.
ws_out=$(MOGU_BROWSER_WS="ws://127.0.0.1:43210/browser" MOGU_UNALLOWED_VAR="secret" \
	GOCACHE="/tmp/fake-gocache" GOMODCACHE="/tmp/fake-gomodcache" \
	bash -euc '
		go() { echo "unexpected go fork" >&2; return 99; }
		. tests/e2e-env.sh
		printf "%s|%s|%s|%s\n" "${MOGU_BROWSER_WS:-}" "${MOGU_UNALLOWED_VAR:-}" "$GOCACHE" "$GOMODCACHE"
	')
[[ $ws_out == "ws://127.0.0.1:43210/browser||/tmp/fake-gocache|/tmp/fake-gomodcache" ]]

# A substituted PID is not sufficient, even for a child in the same cwd.
(cd "$MOGU_E2E/proj" && exec sleep 10) &
decoy=$!
if python3 tests/e2e-stop.py "$decoy" "$MOGU_E2E" "$BASHPID"; then
	kill "$decoy" 2>/dev/null || :
	wait "$decoy" 2>/dev/null || :
	exit 1
fi
kill "$decoy" 2>/dev/null || :
wait "$decoy" 2>/dev/null || :
# Even the genuine daemon is rejected when its expected parent differs.
if python3 tests/e2e-stop.py "$_mogu_daemon_pid" "$MOGU_E2E" 1; then exit 1; fi
mogu_daemon_stop
mogu_daemon_start
mogu_daemon_stop
