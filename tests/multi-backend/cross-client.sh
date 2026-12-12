#!/usr/bin/env bash
# Dedicated multi-backend sandbox; the ordinary browser suite uses Pi only.
set -eu -o pipefail
cd "$(dirname "$0")/../.."
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]]
mkdir -m 700 "$CODEX_HOME"
printf 'cross-client sandbox: %s\n' "$MOGU_E2E"
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
export MOGU_CHROMIUM="${MOGU_CHROMIUM:-/usr/bin/google-chrome-stable}" PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1
[[ -x $MOGU_CHROMIUM ]]
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
codex_peer="$MOGU_SRC/tests/fake_codex_app_server.py"
[[ $# == 0 || ( $# == 1 && $1 == --section-one ) ]]
if [[ $# == 1 ]]; then
  python3 tests/multi-backend/privacy-probe.py seed
  codex_peer="$MOGU_SRC/tests/multi-backend/privacy-codex-peer.py"
fi
printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$codex_peer" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
chmod 600 "$MOGU_STATE_DIR/mogud.json"
for bin in mogu mogud; do go build -o "$MOGU_E2E/$bin" "./cmd/$bin"; done
go build -o "$MOGU_E2E/terminal" ./tests/multi-backend/terminal
export WEB_DIST="$MOGU_E2E/dist" SHOT_DIR="$MOGU_E2E/shots"
(cd web && node node_modules/vite/bin/vite.js build --outDir "$WEB_DIST" --logLevel warn)
trap mogu_daemon_stop EXIT
mogu_daemon_start
field(){ node -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1]))[process.argv[2]])' "$MOGU_STATE_DIR/daemon.json" "$1"; }
connect_env(){ MOGU_URL=$(field url); MOGU_SOCKET=$(field socket); MOGU_TOKEN=$(field token); export MOGU_URL MOGU_SOCKET MOGU_TOKEN; }
connect_env
if [[ $# == 0 ]]; then
  node --test tests/multi-backend/cross-client.test.mjs
else
  node tests/multi-backend/cross-client-journey.mjs hot
  mogu_daemon_stop
  cp "$MOGU_E2E/daemon.out" "$MOGU_E2E/daemon.hot.out"
  cp "$MOGU_E2E/daemon.err" "$MOGU_E2E/daemon.hot.err"
  mogu_daemon_start
  connect_env
  node tests/multi-backend/cross-client-journey.mjs cold
  mogu_daemon_stop
  python3 tests/multi-backend/privacy-probe.py audit
fi
