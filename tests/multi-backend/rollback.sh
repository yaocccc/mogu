#!/usr/bin/env bash
# Linux offline rollback rehearsal. Run from the repository root, never against an existing daemon.
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/codex" && $MOGU_STATE_DIR == "$MOGU_E2E/state" ]]
umask 077
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local PI_BIN="$MOGU_SRC/internal/daemon/testdata/handoff_pi.py"
R=$MOGU_E2E; S=$MOGU_STATE_DIR
oldrev=3c1007f6909d1282aabcb80583b850d4bcc48abf
mkdir "$R/old-src" "$R/bin" "$R/backup"
git archive "$oldrev" go.mod go.sum cmd internal | tar -x -C "$R/old-src"
(cd "$R/old-src" && go build -o "$R/mogud.old" ./cmd/mogud)
go build -o "$R/mogud.new" ./cmd/mogud
go build -o "$R/wire" ./cmd/mogud/testdata/native-wire.go
go build -o "$R/probe" ./tests/multi-backend/rollback-probe.go
use_binary() { [[ -z ${_mogu_daemon_pid:-} && ! -e $S/daemon.json ]]; cp "$1" "$R/next-binary"; mv -T "$R/next-binary" "$R/mogud"; }
use_binary "$R/mogud.new"; ln -s "$MOGU_SRC/tests/fake_codex_app_server.py" "$R/bin/codex"; export PATH="$R/bin:$PATH"
printf '%s\n' '{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":200000}]}}}' > "$PI_CODING_AGENT_DIR/models.json"
# Pre-upgrade CFG and one known pure Pi archive, created before either handoff journey.
printf '{}\n' > "$S/mogud.json"; cp -a "$S/mogud.json" "$R/backup/pre-upgrade.json"
mogu_daemon_start; "$R/wire" pi-only; mogu_daemon_stop
cp -a "$PI_CODING_AGENT_DIR" "$R/backup/pure-pi"; mv "$PI_CODING_AGENT_DIR" "$R/initial-agent"; mkdir "$PI_CODING_AGENT_DIR"; cp "$R/initial-agent/models.json" "$PI_CODING_AGENT_DIR/"
mv "$S" "$R/initial-state"; mkdir "$S"; mv "$R/wire.jsonl" "$R/initial-wire.jsonl"
mkdir -m 700 "$CODEX_HOME"
printf '%s\n' '{"pageSize":1}' > "$CODEX_HOME/fixture.json"
pi_only='{"backends":[{"id":"pi","driver":"pi","name":"Pi","enabled":true}],"defaultBackend":"pi"}'
codex_only='{"backends":[{"id":"codex","driver":"codex","name":"Codex App Server","enabled":true}],"defaultBackend":"codex"}'
both='{"backends":[{"id":"pi","driver":"pi","name":"Pi","enabled":true},{"id":"codex","driver":"codex","name":"Codex App Server","enabled":true}],"defaultBackend":"pi","handoff":{"maxBytes":32768}}'
write_config() { install -m 600 /dev/stdin "$S/mogud.json" <<<"$1"; }
for profile in "$pi_only" "$codex_only" "$both"; do write_config "$profile"; mogu_daemon_start; mogu_daemon_stop; done
# The reusable native wire exercise calls its Codex instance `cx`.
python3 - "$S/mogud.json" <<'PY'
import json,sys
p=sys.argv[1]; v=json.load(open(p)); v['backends'][1]['id']='cx';json.dump(v,open(p,'w'))
PY
mogu_daemon_start; "$R/wire" hot; "$R/probe" receipts > "$R/before.receipts"; mogu_daemon_stop
[[ ! -e "$S/daemon.json" ]]
# No live writers: preserve full stopped state incl. any journal; also make a standalone snapshot.
cp -a "$S" "$R/backup/state"; cp -a "$PI_CODING_AGENT_DIR" "$R/backup/native-pi"; cp -a "$CODEX_HOME" "$R/backup/native-codex"
python3 - "$R" <<'PY'
import sqlite3,sys,os,pathlib
r=pathlib.Path(sys.argv[1]);src=r/'backup/state/sessions/index.sqlite'; dst=r/'backup/offline.sqlite'
assert src.stat().st_mode & 0o777 == 0o600 and src.parent.stat().st_mode & 0o777 == 0o700
with sqlite3.connect(src.as_uri()+'?mode=ro', uri=True) as s,sqlite3.connect(dst) as t:
 s.backup(t); assert t.execute('pragma integrity_check').fetchone()==('ok',) and not t.execute('pragma foreign_key_check').fetchall()
 assert t.execute('select count(*),count(distinct logical_id) from native_sessions').fetchone()==(6,6)
 assert t.execute('select count(*) from logical_sessions where parent_logical_id is null').fetchone()==(6,)
 tables = {r[0] for r in t.execute("select name from sqlite_schema where type='table'")}
 assert {'segments','transfers','turn_targets'}.isdisjoint(tables)
 assert t.execute("select count(*) from native_dispatch where origin_id<>''").fetchone()==(4,)
assert dst.stat().st_mode & 0o777 == 0o600
PY
manifest() { (cd "$1" && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum); }
native_manifest() { manifest "$PI_CODING_AGENT_DIR/sessions"; manifest "$CODEX_HOME/fixture-threads"; }
native_manifest > "$R/before.sha256"
write_config "$pi_only"; mogu_daemon_start; "$R/probe" disabled; mogu_daemon_stop
# Test failures on *copies*, never the original or only backup. A refusal must precede discovery.
refuses() {
 if mogu_daemon_start; then mogu_daemon_stop; echo "unexpectedly started: $1" >&2; return 1; fi
 [[ ! -e "$S/daemon.json" ]]; grep -Fq -- "$2" "$R/daemon.err"; cp "$R/daemon.err" "$R/$1.err"
}
mv "$S" "$R/disabled-state"
for damage in corrupt future; do
 cp -a "$R/backup/state" "$S"
 python3 - "$S/sessions/index.sqlite" "$damage" <<'PY'
import sys,sqlite3
if sys.argv[2]=='future':
 with sqlite3.connect(sys.argv[1]) as c:c.execute('pragma user_version=999')
else:
 with open(sys.argv[1],'r+b') as f:f.write(b'not a SQLite db!')
PY
 index="$S/sessions/index.sqlite"
 before=$(sha256sum "$index")
 if [[ $damage == corrupt ]]; then
  refuses corrupt 'open logical index'
 else
  refuses future 'incompatible index schema 999'
  grep -Fq 'backup saved' "$R/future.err"
  backups=("$S"/sessions/backup-v999-*.sqlite)
  [[ ${#backups[@]} == 1 && -f ${backups[0]} && ! -L ${backups[0]} ]]
  [[ $(stat -c %a "${backups[0]}") == 600 ]]
  cmp "$index" "${backups[0]}"
 fi
 [[ $(sha256sum "$index") == "$before" ]]
 mv "$S" "$R/$damage-state"
done
# Keep native histories and index OUT of the old binary's scope; old readers cannot enforce its ownership.
cp -a "$R/backup/pure-pi" "$R/revert-agent"; export PI_CODING_AGENT_DIR="$R/revert-agent" CODEX_HOME="$R/revert-codex"; mkdir "$CODEX_HOME" "$S"
manifest "$PI_CODING_AGENT_DIR/sessions" > "$R/pure.before"; use_binary "$R/mogud.old"; write_config "$both"
refuses old-config 'unknown field "backends"'; install -m600 "$R/backup/pre-upgrade.json" "$S/mogud.json"
mogu_daemon_start; "$R/probe" old; mogu_daemon_stop; manifest "$PI_CODING_AGENT_DIR/sessions" > "$R/pure.after"; cmp "$R/pure.before" "$R/pure.after"
# Restore a compatible binary FIRST, then the complete stopped state/config at the original paths.
mv "$S" "$R/old-state"; use_binary "$R/mogud.new"; cp -a "$R/backup/state" "$S"; export PI_CODING_AGENT_DIR="$R/agent" CODEX_HOME="$R/codex"
mogu_daemon_start; "$R/wire" cold; "$R/probe" receipts > "$R/after.receipts"; mogu_daemon_stop
cmp "$R/before.receipts" "$R/after.receipts"
native_manifest > "$R/after.sha256"; cmp "$R/before.sha256" "$R/after.sha256"
printf 'Rollback rehearsal passed: %s\n' "$R"
