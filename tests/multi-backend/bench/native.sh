#!/usr/bin/env bash
# Workload check (not a comparable Go microbenchmark); only synthetic native
# processes. Run from the repository root, using the sandbox's own daemon.
set -e
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.* && $CODEX_HOME == "$MOGU_E2E/codex" ]]
mkdir -m 700 "$CODEX_HOME"
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
umask 077
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"}]}' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" > "$MOGU_STATE_DIR/mogud.json"
go build -o "$MOGU_E2E/mogud" ./cmd/mogud
go build -o "$MOGU_E2E/scale-client" ./tests/multi-backend/bench
trap mogu_daemon_stop EXIT
mogu_daemon_start
"$MOGU_E2E/scale-client"
mogu_daemon_stop
# Cold reads have no shared actor or projected history cache. Keep the same
# state, CLI and native data; server launch and route negotiation aren't timed.
for _ in {1..5}; do
  mogu_daemon_start
  "$MOGU_E2E/scale-client" cold
  mogu_daemon_stop
done
# Source-of-truth side effect counts, not client responses.
python3 - "$MOGU_E2E" <<'PY'
import collections,json,pathlib,sqlite3,sys
root=pathlib.Path(sys.argv[1]); pi,cx=[collections.Counter(json.loads(x)[key] for x in (root/file).read_text().splitlines()) for file,key in [('wire.jsonl','kind'),('codex/fixture-counts.jsonl','action')]]
assert (pi['settings_at_prompt'], cx['turn/start'], pi['start'], cx['create'],cx['thread/resume'])==(16,15,16,1,14),(pi,cx)
db=sqlite3.connect((root/'state/sessions/index.sqlite').as_uri()+'?mode=ro',uri=True)
assert db.execute('select count(*) from segments').fetchone()==(31,)
assert db.execute("select count(*) from transfers where result='verified'").fetchone()==(30,)
print('31 native sends, 30 verified handoffs, Pi starts=16, Codex create/resume=1/14; sandbox',root)
PY
