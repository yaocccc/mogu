#!/usr/bin/env bash
# Run from any directory in a dedicated shell.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
cd "$MOGU_SRC"
# Same prerequisite as the documented interactive helper: bin/mogud is built.
[[ -x bin/mogud ]]
for flags in '--agent-dir /tmp' '--pi pi' '--listen :0' '-- --help'; do
	read -ra args <<< "$flags"
	if mogu_daemon_start "${args[@]}"; then exit 1; fi
done
# Unsupported pidfd/procfs must fail before spawning any daemon.
python3() { return 1; }
if mogu_daemon_start; then exit 1; fi
unset -f python3
[[ -z ${_mogu_daemon_pid:-} && ! -e $MOGU_STATE_DIR/daemon.json ]]
trap mogu_daemon_stop EXIT
mogu_daemon_start --no-plan-usage
# A substituted PID is not sufficient, even for a child in the same cwd.
(cd "$MOGU_E2E/proj" && exec sleep 1) &
decoy=$!
if python3 tests/e2e-stop.py "$decoy" "$MOGU_E2E" "$BASHPID"; then exit 1; fi
wait "$decoy"
# Even the genuine daemon is rejected when its expected parent differs.
if python3 tests/e2e-stop.py "$_mogu_daemon_pid" "$MOGU_E2E" 1; then exit 1; fi
mogu_daemon_stop
mogu_daemon_start
mogu_daemon_stop
