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
[[ ! -e $PI_CODING_AGENT_DIR/extensions ]]
chmod 600 "$MOGU_STATE_DIR/mogud.json"
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":128000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
mogu_daemon_start

"$MOGU_E2E/shot" -w 110 -h 34 -- "$MOGU_E2E/mogu" --cwd "$MOGU_E2E/proj" -- \
  wait:1200 key:enter wait:500 'text:Review the current project' key:enter \
  'shot-on:✓ 2 turns' text:/context key:enter 'shot-on:43,520 / 128,000' \
  key:tab 'shot-on:Def ≈59' key:enter 'shot-on:esc back' \
  key:esc wait:150 key:end 'shot-on:No observed tool blocks' \
  key:home wait:150 text:/ 'text:errors: 1' 'shot-on:1/3' \
  key:tab 'shot-on:Cache read: 21,504' > "$MOGU_E2E/screens.txt"
cp -- "$MOGU_E2E/screens.txt" "$out/screens.txt"
for pair in 2:overview 3:tools 4:tool-detail 5:write-detail 6:search 7:history; do
  awk -v n="${pair%:*}" '/^===== shot / { show = ($3 == n); next } show' "$MOGU_E2E/screens.txt" > "$out/${pair#*:}.txt"
done
has() { local f=$out/$1.txt; shift; for s; do grep -Fq -- "$s" "$f" || { echo "$f lacks: $s" >&2; exit 1; }; done; }
lacks() { local f=$out/$1.txt; shift; for s; do ! grep -Fq -- "$s" "$f" || { echo "$f shows: $s" >&2; exit 1; }; done; }
# Expected rows and values match internal/daemon/plugin_panel_wire_test.go.
has overview '43,520 / 128,000' 'Session context · pi · live · fixture-model' 'Recorded context estimates' \
  'System prompt' 'Instructions' 'Skills' 'Tool definitions' '154' '56.6%' 'Tool calls' 'Tool output' \
  '272' '100%' 'Tools (3)' History
lacks overview 'Mogu history estimates' '59.4%'
has tools grep read write 'Def ≈59' 'Def ≈41' 'Def ≈54'
has tool-detail 'Search file contents for a pattern' 'Recorded definition: ≈59 tokens' \
  'Blocks: 2' 'Est. tokens: 29' 'Errors: 1' 'Running: 0'
has write-detail 'Create a file or replace its contents.' 'Recorded definition: ≈54 tokens' 'No observed tool blocks.'
lacks write-detail 'Blocks:' 'Errors:'
has search 'Search: errors: 1' '1/3' grep 'Def ≈59'
lacks search 'Def ≈41' 'Def ≈54'
has history 'Mogu history estimates' '59.4%' '69' 'Cache read: 21,504' 'Cache write: 1,024'
lacks history 'Unavailable: system prompt' '56.6%'
# Only the panel body: the transcript beside it may show the conversation.
panel=$(sed -n '/╭─ Context/,/╰/s/^.*│ │//p' "$out"/{overview,tools,tool-detail,write-detail,search,history}.txt)
[[ $panel == *'Def ≈59'* && $panel == *'Cache read'* ]] || { echo 'Context panel body not found' >&2; exit 1; }
for s in 'Review the current' 'project layout' 'inspect the project' 'Fixture prompt' search-main \
  README.md src/main.go 'Directory not found' 'Run the test' TODO arguments properties parameters \
  SYSTEM_PRIVATE INSTRUCTIONS_PRIVATE SKILL_PRIVATE PATH_PRIVATE SCHEMA_PRIVATE AGENTS.md \
  'Unavailable: system prompt' "$MOGU_E2E"; do
  [[ $panel != *"$s"* ]] || { echo "Context panel shows: $s" >&2; exit 1; }
done
printf 'Context captures: %s\n' "$out"
