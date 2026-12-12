"""Section 1 synthetic native fixtures; read-only privacy and provenance oracle."""
import base64
import hashlib
import json
import os
from pathlib import Path
import secrets
import sqlite3
import sys
import time
import uuid

root = Path(os.environ['MOGU_E2E']).resolve(strict=True)
assert root.parent == Path('/tmp') and root.name.startswith('mogu-e2e.')
assert Path.home().resolve() == root / 'home'
assert Path(os.environ['MOGU_STATE_DIR']).resolve() == root / 'state'
assert Path(os.environ['PI_CODING_AGENT_DIR']).resolve() == root / 'agent'
assert Path(os.environ['CODEX_HOME']).resolve() == root / 'codex'
os.umask(0o077)
cwd = str(root / 'proj')
pi = root / 'agent/sessions' / ('--' + cwd.strip('/').replace('/', '-') + '--')
cx = root / 'codex/fixture-threads'
spec = root / 'fixture-inputs.json'

def put(path, data):
    path.write_text(json.dumps(data))

def rows(path):
    return [json.loads(s) for s in path.read_text().splitlines()] if path.exists() else []

def seed():
    assert not spec.exists() and not (root / 'state/sessions/index.sqlite').exists()
    pi.mkdir(parents=True)
    cx.mkdir()
    # The shared peers normally advertise different fixture model names. Use
    # the identical Codex protocol/side-effect implementation with its model
    # literal renamed in this sandbox only, so label equality is not identity.
    shared = Path(__file__).resolve().parents[1] / 'fake_codex_app_server.py'
    src = shared.read_text()
    assert "['codex-fixture', 'codex-fixture-mini']" in src
    twin = root / 'codex-fixture-peer'
    twin.write_text(src.replace('codex-fixture', 'fixture-model'))
    twin.chmod(0o700)
    uid = lambda: str(uuid.uuid4())
    s = {k: k + '-' + secrets.token_hex(8) for k in ('middle', 'include', 'omit', 'tool', 'image', 'key', 'other', 'cxnote')}
    # Use a real 1x1 PNG with a tagged ancillary chunk. Check both raw payload
    # and its wire encoding, not just the human-readable tag.
    import zlib, struct
    png = base64.b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aQn0AAAAASUVORK5CYII=')
    chunk = b'tEXtComment\x00' + s['image'].encode()
    s['encoded'] = base64.b64encode(png[:-12]+struct.pack('>I',len(chunk)-4)+chunk+struct.pack('>I',zlib.crc32(chunk))+png[-12:]).decode()
    s['p'], s['c'] = uid(), uid()
    put(spec, s)
    for name in ('orchard','separate'):
        header = dict(type='session', version=3, id=s['p'] if name=='orchard' else uid(), cwd=cwd, timestamp='2025-01-01T00:00:00Z')
        records = [header]
        def msg(role, content, **kw):
            n = len(records)
            records.append(dict(type='message', id=f'p{n}', parentId=None if n==1 else f'p{n-1}', message=dict(role=role,content=content,timestamp=n,**kw)))
        def text(v): return {'type':'text','text':v}
        if name=='orchard':
            msg('user',[text('orchard task '+s['include']),dict(type='image',mimeType='image/png',data=s['encoded'])])
            msg('assistant',[dict(type='toolCall',id='lookup',name='read',arguments={'path':'fixture'}),dict(type='thinking',thinking='API_KEY='+s['key'])],stopReason='toolUse')
            msg('toolResult',[text(s['tool'])],toolCallId='lookup',toolName='read')
            # Multiline tool-like assistant output is ineligible for export.
            msg('assistant',[text('```text\n'+s['omit']+'\n```')],stopReason='stop')
        else:
            msg('user',[text('unrelated conversation '+s['other']+' API_KEY='+s['key'])])
            msg('assistant',[text('unrelated answer')],stopReason='stop')
        (pi/(name+'.jsonl')).write_text(''.join(json.dumps(v)+'\n' for v in records))
    tid=s['c']; stamp=int(time.time())-3600
    put(cx/(tid+'.json'),dict(id=tid,sessionId=tid,projectId=None,cliVersion='0.153.2',preview='',createdAt=stamp,updatedAt=stamp,cwd=cwd,source='cli',status={'type':'idle'},ephemeral=False,historyMode='legacy',modelProvider='openai',_archived=False,_model='fixture-model',turns=[dict(id=uid(),status='completed',itemsView='full',items=[dict(id=uid(),type='userMessage',content=[text('citrus task '+s['cxnote'])]),dict(id=uid(),type='agentMessage',text='native citrus answer')])]))

def audit():
    s=json.loads(spec.read_text()); state=json.loads((root/'journey-state.json').read_text())
    banned=[s[k] for k in ('omit','tool','image','encoded','key','other')]
    marks=banned+[s[k] for k in ('include','middle','cxnote')]
    def clean(blob, markers, label):
        for m in markers:
            assert m.encode() not in blob, 'unexpected sentinel in '+label
    # Scan *all* logical cells (BLOBs as bytes) and all directory contents,
    # including any rollback journal, WAL, temp or backup. Never scan native
    # stores as if they were the index: their transcript is intentional.
    d=root/'state/sessions'; db=sqlite3.connect((d/'index.sqlite').as_uri()+'?mode=ro',uri=True)
    db.execute('pragma query_only=on'); db.execute('begin')
    tables=[r[0] for r in db.execute("select name from sqlite_schema where type='table'")]; cells=0
    for name in tables:
        for row in db.execute('select * from "'+name.replace('"','""')+'"'):
            for v in row:
                clean(v if isinstance(v,bytes) else str(v).encode(),marks,'logical index '+name); cells+=1
    files=0
    for p in d.rglob('*'):
        assert not p.is_symlink()
        if p.is_file(): clean(p.read_bytes(),marks,'index directory'); files+=1
    assert files and cells
    for p in [root/'daemon.hot.out',root/'daemon.hot.err',root/'daemon.out',root/'daemon.err']:
        clean(p.read_bytes(),marks,'daemon log')
    counts=rows(root/'codex/fixture-counts.jsonl'); clean(json.dumps(counts).encode(),marks,'Codex counter log')
    assert not any(v['action']=='inject' for v in counts), 'unexpected separate native injection'
    wire=rows(root/'wire.jsonl'); prompts=[v['command'] for v in wire if v['kind']=='command' and v['command']['type']=='prompt']
    # Pi wire.jsonl is the fixture's TEST-ONLY unredacted native peer tap, not
    # a daemon log. Inspect every actual outbound prompt (same-scope and cross).
    all_users={}
    for p in cx.glob('*.json'):
        t=json.loads(p.read_text()); all_users[t['id']]=[part['text'] for u in t['turns'] for i in u['items'] if i['type']=='userMessage' for part in i['content'] if part['type']=='text']
    # Assert fixture preconditions in the original stores. An absent canary is
    # not evidence of filtering. Never dump the fixture bytes on failure.
    orchard=(pi/'orchard.jsonl').read_bytes(); separate=(pi/'separate.jsonl').read_bytes()
    assert all(s[k].encode() in orchard for k in ('include','middle','omit','tool','encoded','key'))
    assert s['image'].encode() in base64.b64decode(s['encoded'])
    assert all(s[k].encode() in separate for k in ('other','key'))
    assert s['cxnote'] in all_users[s['c']][0]
    evidence=[]
    for direction,ids in state['ids'].items():
        assert len(ids)==len(set(ids))==3
        refs=[]
        for logical in ids:
            native=list(db.execute('select logical_id,driver,native_id from native_sessions where logical_id=?',(logical,)))
            assert len(native)==1
            refs.extend(native)
            for table in ('segments','transfers'):
                assert db.execute('select count(*) from '+table+' where logical_id=?',(logical,)).fetchone()[0]==0
        ds=['pi','codex','pi'] if direction=='p' else ['codex','pi','codex']
        assert [r[1] for r in refs]==ds and len({r[2] for r in refs})==3
        expected=state['texts'][direction]
        natives={}
        for (_,backend,nid),length in zip(refs,[10,5,3]):
            if backend=='codex': native=all_users[nid]
            else:
                candidates=[rows(p) for p in pi.glob('*.jsonl')]; rec=next(r for r in candidates if r[0]['id']==nid)
                native=[''.join(v.get('text','') for v in r['message']['content'] if v['type']=='text') for r in rec if r.get('message',{}).get('role')=='user']
            assert len(native)==length, 'unexpected native turn count'
            natives[nid]=native
        for beg,end,i in [(0,10,0),(10,15,1),(15,18,2)]:
            nid=refs[i][2]; block=natives[nid]
            assert len(block)==end-beg
            for n,msg in enumerate(block,beg):
                assert msg.endswith(expected[n]), 'actual native user order/input'
                if n in (10,15):
                    assert msg.count('# Conversation Handoff')==1
                    assert msg.endswith('## Current Request\n\n'+expected[n])
                    assert all(previous in msg for previous in expected[:n])
                    other_scope=[s['cxnote']] if direction=='p' else [s['include'],s['middle']]
                    clean(msg.encode(),banned+other_scope,'handoff')
                    if n==10:
                        for k in (('include','middle') if direction=='p' else ('cxnote',)):
                            assert s[k] in msg, 'missing permitted excerpt '+k
                        if direction=='p': assert 'SLOW_DONE' in msg, 'handoff missed the settled source tail'
                    else:
                        assert expected[14] in msg, 'return skipped intervening work'
                        assert s['include' if direction=='p' else 'cxnote'] in msg,'lost the original task on return'
                else: assert msg==expected[n], 'unexpected wrapper'
        digest=lambda v: hashlib.sha256(v.encode()).hexdigest()[:12]
        evidence.append({'direction':direction,'sessions':[{'id':digest(lid),'native':digest(ni),'driver':kind,'turns':n} for (lid,kind,ni),n in zip(refs,[10,5,3])]})
    # 2 imported first turns aren't sends by this daemon. 17 new per run,
    # plus a direct Codex draft. Count Pi prompt request and matching ACK in
    # the peer tap, using (process,id) rather than timestamps or prompt text.
    sent={(v['pid'],v['command']['id']) for v in wire if v['kind']=='command' and v['command']['type']=='prompt'}
    ack={(v['pid'],v['event']['id']) for v in wire if v['kind']=='event' and v['event'].get('command')=='prompt' and v['event'].get('success') is True}
    assert len(prompts)==17 and len(sent)==17 and sent==ack
    for cmd in prompts: clean(json.dumps(cmd).encode(),banned,'Pi outbound prompt')
    starts=[v for v in counts if v['action']=='turn/start']; assert len(starts)==18 and len({v['turn'] for v in starts})==18
    frames=rows(root/'cx-wire-counts.jsonl'); clean(json.dumps(frames).encode(),marks,'Codex frame counts')
    rx={(v['pid'],v['rpc']) for v in frames if v['kind']=='received'}
    tx={(v['pid'],v['rpc']) for v in frames if v['kind']=='accepted'}
    effects={v['turn'] for v in starts}
    assert len(frames)==36 and len(rx)==18 and rx==tx, 'Codex request/ACK mismatch'
    assert effects=={v['turn'] for v in frames if v['kind']=='accepted'}, 'ACK without a native effect'
    completed=[r[0] for r in db.execute("select native_receipt from operations where kind like 'submit:%' and stage='completed'")]
    assert len(completed)==35
    # Legacy Pi ACKs do not promise persistent native turn IDs; their real
    # RPC correlation is checked above. Every Codex turn has a native ID.
    assert {v['turn'] for v in starts} <= set(completed), 'unmatched native Codex acceptance'
    report={'sessions':evidence,'importedTurns':2,'piPromptWrites':len(sent),'piAccepted':len(ack),'codexStartWrites':len(rx),'codexStartACKs':len(tx),'codexNativeStartEffects':len(starts),'codexMatchedReceipts':len(starts),'completedOperations':len(completed),'logicalTables':len(tables),'cellsScanned':cells,'indexFilesScanned':files}
    put(root/'p7-evidence.json',report); print(json.dumps(report,indent=2))

if __name__=='__main__':
    {'seed':seed,'audit':audit}[sys.argv[1]]()
