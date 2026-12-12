#!/usr/bin/env bash
# Real Chromium reading above the fold while a separate PTY switches its writer.
set -euo pipefail
cd "$(dirname "$0")/../../.."
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]]
mkdir -m 700 "$CODEX_HOME"
printf 'client retention sandbox: %s\n' "$MOGU_E2E"
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export MOGU_CHROMIUM="${MOGU_CHROMIUM:-/usr/bin/google-chrome-stable}" PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1
export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py" WEB_DIST="$MOGU_E2E/dist" SHOT_DIR="$MOGU_E2E/shots"
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
chmod 600 "$MOGU_STATE_DIR/mogud.json"
for bin in mogu mogud; do go build -o "$MOGU_E2E/$bin" "./cmd/$bin"; done
go build -o "$MOGU_E2E/terminal" ./tests/multi-backend/terminal
(cd web && node node_modules/vite/bin/vite.js build --outDir "$WEB_DIST" --logLevel warn)
trap mogu_daemon_stop EXIT
mogu_daemon_start
field(){ node -e 'process.stdout.write(JSON.parse(require("fs").readFileSync(process.argv[1]))[process.argv[2]])' "$MOGU_STATE_DIR/daemon.json" "$1"; }
MOGU_URL=$(field url); MOGU_SOCKET=$(field socket); MOGU_TOKEN=$(field token); export MOGU_URL MOGU_SOCKET MOGU_TOKEN
node --test tests/multi-backend/trace/retention.mjs
