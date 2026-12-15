#!/usr/bin/env bash
# Usage: bash tests/context-preview.sh /tmp/context-preview
set -euo pipefail
[[ $# == 1 && -n $1 ]] || { echo "Usage: $0 OUTPUT_DIR" >&2; exit 2; }
mkdir -p -- "$1"
out=$(cd -- "$1" && pwd)
cd "$(dirname "$0")/.."
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $PI_BIN == "$MOGU_SRC/tests/fake_rpc.py" ]]
export LANG=en_US.UTF-8 GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local MOGU_TEST_CONTEXT=1
go build -o "$MOGU_E2E/mogud" ./cmd/mogud
go build -o "$MOGU_E2E/mogu" ./cmd/mogu
go build -o "$MOGU_E2E/shot" ./tests/ptyshot
mkdir -m 700 "$MOGU_STATE_DIR/plugins"
install -m 600 examples/plugins/context.lua "$MOGU_STATE_DIR/plugins/context.lua"
printf '%s\n' '{"plugins":["context"]}' > "$MOGU_STATE_DIR/mogud.json"
chmod 600 "$MOGU_STATE_DIR/mogud.json"
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":128000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
mogu_daemon_start

"$MOGU_E2E/shot" -w 110 -h 34 -- "$MOGU_E2E/mogu" --cwd "$MOGU_E2E/proj" -- \
  wait:1200 key:enter wait:500 'text:Review the current project' key:enter \
  'shot-on:✓ 1 turn' text:/context key:enter 'shot-on:43,520 / 128,000' \
  key:tab 'shot-on:grep' key:enter 'shot-on:esc back' \
  key:esc wait:150 text:/ text:ignoreCase 'shot-on:1/9' \
  key:tab 'shot-on:Review keyboard navigation' key:tab 'shot-on:Cache read: 21,504' > "$MOGU_E2E/screens.txt"
for pair in 2:overview 3:tools 4:tool-detail 5:search 6:skill-detail 7:messages; do
  awk -v n="${pair%:*}" '/^===== shot / { show = ($3 == n); next } show' "$MOGU_E2E/screens.txt" > "$out/${pair#*:}.txt"
done
grep -Fq '43,520 / 128,000' "$out/overview.txt"
grep -Fq 'ignoreCase' "$out/tool-detail.txt"
grep -Fq 'Search file contents' "$out/tool-detail.txt"
grep -Fq 'Search: ignoreCase' "$out/search.txt"
grep -Fq 'Cache write: 1,024' "$out/messages.txt"
printf 'Context captures: %s\n' "$out"
