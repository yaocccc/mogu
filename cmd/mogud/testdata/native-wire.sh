#!/usr/bin/env bash
# Run from the repository root. Real mogud, synthetic stdio backends only.
set -e
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.* && $CODEX_HOME == "$MOGU_E2E/codex" ]]
mkdir -m 700 "$CODEX_HOME"
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
export PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
go build -o "$MOGU_E2E/mogud" ./cmd/mogud
go build -o "$MOGU_E2E/client" ./cmd/mogud/testdata/native-wire.go
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
printf '%s\n' '{"pageSize":1}' > "$CODEX_HOME/fixture.json"
# No mogud.json and no flags. Resolve only the synthetic Codex executable.
mkdir -m 700 "$MOGU_E2E/bin"
ln -s "$MOGU_SRC/tests/fake_codex_app_server.py" "$MOGU_E2E/bin/codex"
export PATH="$MOGU_E2E/bin:$PATH"
mogu_daemon_start
"$MOGU_E2E/client" auto
mogu_daemon_stop
[[ ! -e $MOGU_STATE_DIR/mogud.json ]]
mkdir -m 700 "$MOGU_E2E/broken"
printf '%s\n' '{"wrongHome":true}' > "$MOGU_E2E/broken/fixture.json"
printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"},{"id":"pi","driver":"pi","enabled":true,"root":"%s"},{"id":"broken","driver":"codex","enabled":true,"bin":"%s","root":"%s"}],"defaultBackend":"cx"}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" "$PI_CODING_AGENT_DIR" "$MOGU_SRC/tests/fake_codex_app_server.py" "$MOGU_E2E/broken" > "$MOGU_STATE_DIR/mogud.json"
chmod 600 "$MOGU_STATE_DIR/mogud.json"
mogu_daemon_start
"$MOGU_E2E/client" hot
mogu_daemon_stop
mogu_daemon_start
"$MOGU_E2E/client" cold
mogu_daemon_stop
# Inspect only the stopped sandbox's index. Independent sessions require no
# segment, transfer or turn-to-segment mapping, even after a cold restart.
python3 - "$MOGU_STATE_DIR/sessions/index.sqlite" <<'PYSQL'
import pathlib, sqlite3, sys
with sqlite3.connect(pathlib.Path(sys.argv[1]).as_uri()+'?mode=ro',uri=True) as db:
    assert db.execute('select count(*), count(distinct logical_id) from native_sessions').fetchone() == (6,6)
    tables = {r[0] for r in db.execute("select name from sqlite_schema where type='table'")}
    assert {'segments','transfers','turn_targets'}.isdisjoint(tables)
    assert db.execute("select count(*) from native_dispatch where origin_id<>''").fetchone() == (0,)
PYSQL
printf '{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"%s","root":"%s"}]}\n' "$MOGU_SRC/tests/fake_codex_app_server.py" "$CODEX_HOME" > "$MOGU_STATE_DIR/mogud.json"
mogu_daemon_start
"$MOGU_E2E/client" codex-only
mogu_daemon_stop
install -m 600 /dev/stdin "$MOGU_STATE_DIR/mogud.json" <<<'{"backends":[{"id":"pi","driver":"pi","name":"Pi","enabled":true}],"defaultBackend":"pi"}'
mogu_daemon_start
"$MOGU_E2E/client" pi-only
mogu_daemon_stop
printf '%s\n' '{"backends":[]}' > "$MOGU_STATE_DIR/mogud.json"
mogu_daemon_start
"$MOGU_E2E/client" disabled
