#!/bin/sh
# Source this file to get an isolated Mogu sandbox driven by the fake Pi:
#
#   . tests/e2e-env.sh              # creates a temp root, exports the env
#   mogu_daemon_start            # starts bin/mogud in the background
#   bin/ptyshot -w 110 -h 32 -- bin/mogu -- wait:1000 key:ctrl+n wait:1200 shot
#   mogu_daemon_stop
#
# Nothing here touches the real HOME, agent directory, sessions or models, and
# the helpers only ever start or stop the sandbox daemon, never the user's own.
MOGU_SRC=$(cd "$(dirname "${BASH_SOURCE:-$0}")/.." && pwd)
MOGU_E2E=${MOGU_E2E:-$(mktemp -d /tmp/mogu-e2e.XXXXXX)}
mkdir -p "$MOGU_E2E/home" "$MOGU_E2E/state" "$MOGU_E2E/agent" "$MOGU_E2E/proj"
chmod 700 "$MOGU_E2E/state"
export MOGU_SRC MOGU_E2E
# Keep the Go caches of the real user so builds still work under the fake HOME.
GOCACHE=$(go env GOCACHE) GOMODCACHE=$(go env GOMODCACHE) GOPATH=$(go env GOPATH)
export GOCACHE GOMODCACHE GOPATH
export HOME="$MOGU_E2E/home" MOGU_STATE_DIR="$MOGU_E2E/state"
export PI_CODING_AGENT_DIR="$MOGU_E2E/agent" MOGU_TEST_DIR="$MOGU_E2E"
unset MOGU_URL MOGU_TOKEN PI_BIN

mogu_daemon_start() {
	(cd "$MOGU_E2E/proj" && nohup "$MOGU_SRC/bin/mogud" --listen 127.0.0.1:0 \
		--pi "$MOGU_SRC/tests/fake_rpc.py" "$@" >"$MOGU_E2E/daemon.out" 2>"$MOGU_E2E/daemon.err" &)
	for _ in 1 2 3 4 5 6 7 8 9 10; do
		[ -f "$MOGU_STATE_DIR/daemon.json" ] && return 0
		sleep 0.2
	done
	cat "$MOGU_E2E/daemon.err" >&2
	return 1
}

mogu_daemon_stop() {
	[ -f "$MOGU_STATE_DIR/daemon.json" ] || return 0
	kill -TERM "$(sed -n 's/.*"pid": *\([0-9]*\).*/\1/p' "$MOGU_STATE_DIR/daemon.json")"
}
