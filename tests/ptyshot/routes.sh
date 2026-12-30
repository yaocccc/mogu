#!/usr/bin/env bash
# Run from repo root. Production TUI and daemon; native executables are fixtures.
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]]
mkdir -m 700 "$CODEX_HOME"
export LANG=zh_CN.UTF-8 # the screenshot assertions below use the Chinese UI
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
go build -o "$MOGU_E2E/" ./cmd/mogud ./cmd/mogu ./tests/ptyshot
client=$MOGU_E2E/mogu
shot() { "$MOGU_E2E/ptyshot" -w 72 -h 25 -- "$client" --cwd "$MOGU_E2E" "$@"; }
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
printf '%s\n' '{"pageSize":1,"requests":["command"],"approvalBeforeAck":true}' > "$CODEX_HOME/fixture.json"
printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
chmod 600 "$MOGU_STATE_DIR/mogud.json"
mogu_daemon_start
# See multi-backend-e2e.sh for the full histories. Here the same terminal
# prepares an explicit /handoff draft to Pi and keeps an unsent draft over a daemon restart.
shot -- 'shot-on:⌘ · codex-fixture' \
  key:ctrl+l 'shot-on:▎  codex-fixture' key:tab 'shot-on:▎ codex-fixture' key:shift+tab 'shot-on:3 models' key:enter \
  text:p6-pty-one key:enter 'shot-on:fixture action' text:y 'shot-on:fixture answer' \
  text:/handoff key:enter 'shot-on:交接到其他后端' text:pi key:enter 'shot-on:## Current Request' \
  text:p6-pty-two key:enter 'shot-on:Fixture prompt completed' text:p6-unsent 'shot-on:p6-unsent' \
  'sh:touch "$MOGU_E2E/restart-request"' 'shot-on:已重新打开会话' 'shot-on:π · fixture-model' > "$MOGU_E2E/screens.txt" &
pid=$!
for i in {1..250}; do [[ -e $MOGU_E2E/restart-request ]] && break; kill -0 "$pid" 2>/dev/null || break; sleep .1; done
[[ -e $MOGU_E2E/restart-request ]] || { wait "$pid"; exit 1; }
mogu_daemon_stop
mogu_daemon_start
wait "$pid"
grep -Eq '全部 +cx +pi +3 models' "$MOGU_E2E/screens.txt"
reopened=$(tail -n 25 "$MOGU_E2E/screens.txt")
for text in p6-pty-one 'fixture answer' p6-pty-two 'Fixture prompt completed' p6-unsent; do
  [[ $reopened == *"$text"* ]] || { echo "Missing after restart: $text" >&2; exit 1; }
done

# Continue that target, then create a separate Pi session to open by file.
shot -c -- 'shot-on:p6-pty-two' 'shot-on:Fixture prompt completed' key:ctrl+n key:ctrl+l 'shot-on:tab/←→ 后端' key:shift+tab 'shot-on:▎ fixture-model' key:enter \
  text:p6-pure-pi key:enter 'shot-on:p6-pure-pi' 'shot-on:Fixture prompt completed' > "$MOGU_E2E/continue.txt"
files=$(python3 - <<'PY'
import json, os, uuid
from pathlib import Path
cx=[json.loads(l)['action'] for l in (Path(os.environ['CODEX_HOME'])/'fixture-counts.jsonl').read_text().splitlines()]
assert all(cx.count(k)==1 for k in ['turn/start','create','command-accepted'])
assert not {'unexpected-answer','invalid-answer'}.intersection(cx)
pi=[json.loads(l) for l in (Path(os.environ['MOGU_E2E'])/'wire.jsonl').read_text().splitlines()]
starts=[o['argv'] for o in pi if o['kind']=='start']
assert len(starts)==sum(o['kind']=='settings_at_prompt' for o in pi)==2
handoff, pure=[o['command']['message'] for o in pi if o['kind']=='command' and o['command']['type']=='prompt']
assert handoff.endswith('## Current Request\n\np6-pty-two') and pure=='p6-pure-pi'
p=Path(starts[-1][starts[-1].index('--session')+1]).resolve(strict=True)
assert p.is_relative_to(Path(os.environ['PI_CODING_AGENT_DIR']).resolve()/'sessions')
# The pure session and the large history have independent native identities.
uid = str(uuid.uuid4())
large = p.with_name('2026-01-01T00-00-00-000Z_'+uid+'.jsonl')
records = [{'type':'session','version':3,'id':uid,'cwd':os.environ['MOGU_E2E']},
           {'type':'message','id':'large','parentId':None,'message':{'role':'user','timestamp':1,
            'content':[{'type':'text','text':('large history fixture ' * 4000)+'automatic-history-complete'}]}}]
large.write_text(''.join(json.dumps(r)+'\n' for r in records))
print(p, large, sep='\n')
PY
)
mapfile -t paths <<< "$files"
shot --session "${paths[0]}" -- 'shot-on:p6-pure-pi' > "$MOGU_E2E/file.txt"
! grep -Fq 'p6-pty-two' "$MOGU_E2E/file.txt" || exit 1

# A native Pi model with adjustable thinking, but no service tiers. No turn is sent.
mogu_daemon_stop
printf '{"backends":[{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
printf '%s\n' '{"providers":{"openai-codex":{"models":[{"id":"fixture-pi","reasoning":true,"contextWindow":65536}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
printf '%s\n' '{"defaultProvider":"openai-codex","defaultModel":"fixture-pi","defaultThinkingLevel":"high"}' > "$PI_CODING_AGENT_DIR/settings.json"
mogu_daemon_start
settings_shot() {
  shot -- 'shot-on:fixture-pi high' key:ctrl+l 'shot-on:Thinking' > "$1"
  ! grep -Fq 'Fastmode' "$1" || exit 1
}
settings_shot "$MOGU_E2E/settings.txt"
if [[ ${1:-} == --compare-head ]]; then
  mkdir "$MOGU_E2E/head"
  git archive HEAD | tar -x -C "$MOGU_E2E/head"
  (cd "$MOGU_E2E/head" && go build -o "$MOGU_E2E/head-mogu" ./cmd/mogu)
  client="$MOGU_E2E/head-mogu" settings_shot "$MOGU_E2E/settings-head.txt"
fi

# Wait for loading and completion without keyboard input.
shot --session "${paths[1]}" -- 'shot-on:加载中…' 'shot-on:automatic-history-complete' > "$MOGU_E2E/loading.txt"
echo 'PTY: restart, unsent draft, continue, native file, Pi thinking settings and automatic history loading passed.'
