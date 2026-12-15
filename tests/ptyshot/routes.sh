#!/usr/bin/env bash
# Run from repo root. Production TUI and daemon; native executables are fixtures.
set -e
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" ]]
mkdir -m 700 "$CODEX_HOME"
export LANG=zh_CN.UTF-8 # the screenshot assertions below use the Chinese UI
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
go build -o "$MOGU_E2E/mogud" ./cmd/mogud
go build -o "$MOGU_E2E/mogu" ./cmd/mogu
go build -o "$MOGU_E2E/shot" ./tests/ptyshot
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
printf '%s\n' '{"pageSize":1,"requests":["command"],"approvalBeforeAck":true}' > "$CODEX_HOME/fixture.json"
printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
chmod 600 "$MOGU_STATE_DIR/mogud.json"
mogu_daemon_start
"$MOGU_E2E/shot" -w 72 -h 25 -- "$MOGU_E2E/mogu" --cwd "$MOGU_E2E" -- wait:1300 key:enter wait:500 key:ctrl+l wait:600 shot key:shift+tab wait:180 shot key:enter wait:300 text:p6-pty-one key:enter wait:900 shot text:y wait:2000 shot key:ctrl+l wait:600 shot key:tab wait:150 shot key:enter wait:500 text:p6-pty-two key:enter wait:2800 shot text:p6-unsent 'sh:touch "$MOGU_E2E/restart-request"; for i in {1..100}; do [[ -f "$MOGU_E2E/restarted" ]] && exit 0; sleep .1; done; exit 1' wait:2000 shot > "$MOGU_E2E/screens.txt" &
shot_pid=$!
for i in {1..250}; do [[ -f "$MOGU_E2E/restart-request" ]] && break; sleep .1; done
[[ -f "$MOGU_E2E/restart-request" ]]
mogu_daemon_stop
mogu_daemon_start
touch "$MOGU_E2E/restarted"
wait "$shot_pid"
if [[ ${MOGU_KEEP_E2E:-0} == 1 ]]; then printf 'PTY evidence: %s\n' "$MOGU_E2E/screens.txt"; fi
grep -Eq '全部 +cx +pi' "$MOGU_E2E/screens.txt"
grep -Eq 'cx +pi +[0-9]+ models' "$MOGU_E2E/screens.txt"
grep -Fq '│  ▎ codex-fixture' "$MOGU_E2E/screens.txt"
grep -Fq 'Tab 后端' "$MOGU_E2E/screens.txt"
grep -q 'fixture answer' "$MOGU_E2E/screens.txt"
# Last screen is a newly opened handle, not an earlier hot snapshot.
awk '/^===== shot 8 =====/{show=1;next} show' "$MOGU_E2E/screens.txt" > "$MOGU_E2E/reopened.txt"
for text in p6-pty-one 'fixture answer' p6-pty-two 'Fixture prompt completed' p6-unsent; do grep -Fq "$text" "$MOGU_E2E/reopened.txt"; done
grep -Fq 'fixture action' "$MOGU_E2E/screens.txt"
grep -Fq ' · cx' "$MOGU_E2E/reopened.txt"
grep -Fq ' · pi' "$MOGU_E2E/reopened.txt"
"$MOGU_E2E/shot" -w 72 -h 25 -- "$MOGU_E2E/mogu" -c --cwd "$MOGU_E2E" -- wait:1300 shot > "$MOGU_E2E/continue.txt"
grep -Fq 'Fixture prompt completed' "$MOGU_E2E/continue.txt"
python3 - <<'PY'
import json, os
from pathlib import Path
cx=[json.loads(l) for l in (Path(os.environ['CODEX_HOME'])/'fixture-counts.jsonl').read_text().splitlines()]
pi=[json.loads(l) for l in (Path(os.environ['MOGU_E2E'])/'wire.jsonl').read_text().splitlines()]
assert sum(o['action']=='turn/start' for o in cx)==1
assert sum(o['action']=='create' for o in cx)==1
assert sum(o['action']=='command-accepted' for o in cx)==1
assert not any(o['action'] in ('unexpected-answer','invalid-answer') for o in cx)
assert sum(o['kind']=='start' for o in pi)==1
assert sum(o['kind']=='settings_at_prompt' for o in pi)==1
PY
# The old --session path still opens a pure Pi session, not a lookalike
# logical tab. First create the separate pure conversation through the TUI.
"$MOGU_E2E/shot" -w 72 -h 25 -- "$MOGU_E2E/mogu" --cwd "$MOGU_E2E" -- wait:1000 key:ctrl+n wait:100 key:ctrl+l wait:500 key:tab wait:150 key:enter wait:200 text:p6-pure-pi key:enter wait:2100 shot > "$MOGU_E2E/pure.txt"
grep -Fq 'Fixture prompt completed' "$MOGU_E2E/pure.txt"
file=$(python3 - <<'PY'
import json, os
from pathlib import Path
rows=[json.loads(l) for l in (Path(os.environ['MOGU_E2E'])/'wire.jsonl').read_text().splitlines()]
starts=[o['argv'] for o in rows if o['kind']=='start']
assert len(starts)==2
p=Path(starts[-1][starts[-1].index('--session')+1]).resolve(strict=True)
assert p.is_relative_to(Path(os.environ['PI_CODING_AGENT_DIR']).resolve()/'sessions')
print(p)
PY
)
"$MOGU_E2E/shot" -w 72 -h 25 -- "$MOGU_E2E/mogu" --cwd "$MOGU_E2E" --session "$file" -- wait:1300 shot > "$MOGU_E2E/file.txt"
grep -Fq 'p6-pure-pi' "$MOGU_E2E/file.txt"
! grep -Fq 'p6-pty-two' "$MOGU_E2E/file.txt" || exit 1

# Single Pi route with a daemon-provided Fastmode setting. No turn is sent.
mogu_daemon_stop
printf '{"backends":[{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}\n' "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
printf '%s\n' '{"providers":{"openai-codex":{"models":[{"id":"fixture-fast","reasoning":true,"contextWindow":65536}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
printf '%s\n' '{"defaultProvider":"openai-codex","defaultModel":"fixture-fast","defaultThinkingLevel":"medium"}' > "$PI_CODING_AGENT_DIR/settings.json"
printf '%s\n' '{"level":"fast"}' > "$PI_CODING_AGENT_DIR/codex-fast.json"
mogu_daemon_start
settings_shot() {
  "$MOGU_E2E/shot" -w 72 -h 25 -- "$1" --cwd "$MOGU_E2E" -- wait:900 key:ctrl+n wait:200 key:ctrl+l wait:500 shot > "$2"
  grep -Fq 'fast x2.5' "$2"
  grep -Fq 'fixture-fast(medium x2.5)' "$2"
  grep -Fq 'Thinking' "$2"
}
settings_shot "$MOGU_E2E/mogu" "$MOGU_E2E/settings.txt"
if [[ ${1:-} == --compare-head ]]; then
  mkdir "$MOGU_E2E/head"
  git archive HEAD | tar -x -C "$MOGU_E2E/head"
  (cd "$MOGU_E2E/head" && go build -o "$MOGU_E2E/head-mogu" ./cmd/mogu)
  settings_shot "$MOGU_E2E/head-mogu" "$MOGU_E2E/settings-head.txt"
fi

# Seed a separate native session in the *fixture* session tree. Capture the
# transient marker, then prove the full text arrives with no keyboard input.
large=$(python3 - "$file" <<'PY'
import json, sys, uuid, os
from pathlib import Path
uid = str(uuid.uuid4())
p = Path(sys.argv[1]).with_name('2026-01-01T00-00-00-000Z_'+uid+'.jsonl')
records = [{'type':'session','version':3,'id':uid,'cwd':os.environ['MOGU_E2E']},
           {'type':'message','id':'large','parentId':None,'message':{'role':'user','timestamp':1,
            'content':[{'type':'text','text':('large history fixture ' * 4000)+'automatic-history-complete'}]}}]
p.write_text(''.join(json.dumps(r)+'\n' for r in records))
print(p)
PY
)
"$MOGU_E2E/shot" -w 72 -h 25 -- "$MOGU_E2E/mogu" --cwd "$MOGU_E2E" --session "$large" -- 'shot-on:加载中…' 'shot-on:automatic-history-complete' > "$MOGU_E2E/loading.txt"
if [[ ${MOGU_KEEP_E2E:-0} == 1 ]]; then printf 'PTY settings and history: %s/{settings,loading}.txt\n' "$MOGU_E2E"; fi
