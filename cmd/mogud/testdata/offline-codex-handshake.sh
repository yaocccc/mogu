#!/usr/bin/env bash
# Optional Linux CLI check. Refuse to start app-server without network isolation.
set -e
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.* && $CODEX_HOME == "$MOGU_E2E/codex" ]]
mkdir -m 700 "$CODEX_HOME"
cd "$MOGU_E2E/proj"
export OUTER_NET=$(readlink /proc/self/ns/net)
unshare -Urn python3 - <<'PY'
import json, os, select, socket, subprocess
from pathlib import Path
assert os.readlink('/proc/self/ns/net') != os.environ['OUTER_NET']
assert [n for _, n in socket.if_nameindex()] == ['lo']
assert not Path('/proc/net/route').read_text().splitlines()[1:]
subprocess.run(['codex', '--version'], check=True)
subprocess.run(['codex', 'app-server', 'generate-json-schema', '--out', os.environ['MOGU_E2E'] + '/schema'], check=True)
with subprocess.Popen(['codex','app-server'], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True) as p:
    try:
        p.stdin.write(json.dumps({'id':1,'method':'initialize','params':{'clientInfo':{'name':'mogu','version':'1'}}})+'\n'); p.stdin.flush()
        assert select.select([p.stdout], [], [], 15)[0], 'no initialize reply'
        r = json.loads(p.stdout.readline())
        assert r['id']==1 and r['result']['codexHome']==os.environ['CODEX_HOME'] and r['result']['userAgent']
        p.stdin.write('{"method":"initialized"}\n'); p.stdin.close()
        assert p.wait(timeout=10)==0
        print('Matched initialize response and CODEX_HOME; initialized sent; exited on EOF.')
    finally:
        if p.poll() is None:
            p.kill(); p.wait()
PY
