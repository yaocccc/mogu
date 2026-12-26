#!/usr/bin/env bash
# Run from any directory in a dedicated shell.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
cd "$MOGU_SRC"
# verify supplies its fresh CLI build. Standalone self-tests must not
# overwrite bin/mogud (or use one left by another checkout or make).
if (( $# )); then
	[[ $# == 1 && $1 == /* && -x $1/mogud ]]
	ln -s "$1/mogud" "$MOGU_E2E/mogud"
else
	go build -o "$MOGU_E2E/mogud" ./cmd/mogud
fi
# Exercise EXIT in fresh shells: a child must never remove its parent's sandbox.
check_exit() {
	local mode=$1 status=0 root
	root=$(MOGU_KEEP_E2E=0 bash -euc '
		. tests/e2e-env.sh
		echo "$MOGU_E2E"
		if [[ $1 == term ]]; then
			ln -s "$2" "$MOGU_E2E/mogud"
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
	' bash "$mode" "$MOGU_E2E/mogud") || status=$?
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
# A substituted PID is not sufficient, even for a child in the same cwd.
# Wait for cd, hold until EOF, and reap the decoy even on interruption.
release_decoy() {
	local status=0
	if [[ -n ${decoy_fd:-} ]]; then exec {decoy_fd}>&-; unset decoy_fd; fi
	if [[ -n ${decoy:-} ]]; then wait "$decoy" || status=$?; unset decoy; fi
	return "$status"
}
mogu_e2e_stop() { release_decoy || :; mogu_daemon_stop; }
coproc DECOY { cd "$MOGU_E2E/proj"; echo ready; read -r || :; }
decoy=$DECOY_PID
decoy_fd=${DECOY[1]}
read -r ready <&"${DECOY[0]}"
[[ $ready == ready ]]
if python3 tests/e2e-stop.py "$decoy" "$MOGU_E2E" "$BASHPID"; then exit 1; fi
kill -0 "$decoy"
release_decoy
# Even the genuine daemon is rejected when its expected parent differs.
if python3 tests/e2e-stop.py "$_mogu_daemon_pid" "$MOGU_E2E" 1; then exit 1; fi
mogu_daemon_stop
mogu_daemon_start
mogu_daemon_stop
