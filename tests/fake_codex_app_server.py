#!/usr/bin/env python3
"""Offline Codex 0.153.2 JSONL peer. Never spawns tools or performs network IO."""
import json
import os
from pathlib import Path
import re
import sys
import time
import threading

# Refuse to persist even fixture data in a personal home or real worktree.
ROOT = next((d for d in Path.home().resolve(strict=True).parents
             if d.name.startswith('mogu-e2e.')), None)
if ROOT is None:
    sys.exit(2)
HOME = Path(os.environ['CODEX_HOME']).resolve(strict=True)
# Go wire cases use a short, per-case root under their private shard.
# Require cwd and CODEX_HOME inside that case, not merely the outer sandbox.
if not ((ROOT.parent == Path('/tmp') or ROOT.parent.match('/tmp/mogu-e2e.??????'))
        and re.fullmatch(r'mogu-e2e\.[\w-]+', ROOT.name)
        and HOME.is_relative_to(ROOT) and Path.home().resolve().is_relative_to(ROOT)
        and Path.cwd().is_relative_to(ROOT) and sys.argv[1:] == ['app-server']):
    sys.exit(2)
os.umask(0o077)
DB = HOME / 'fixture-threads'
DB.mkdir(exist_ok=True)
assert DB.resolve() == DB
LOG = HOME / 'fixture-counts.jsonl'
CONFIG = HOME / 'fixture.json'
loaded = set()
background = {}
stale_reads = set()
local_runs = set()  # Optional volatile activity distinct from durable turn history.
pending = {}
mcp_names = {}
turn_acks = {}  # Optional proof that a native approval can precede the start ACK.
ended_acks = {}  # Release after the binding has observed turn/completed.
held = []
history_pages = {}
initialized = 0


def cfg():
    if CONFIG.is_symlink():
        raise ValueError()
    return json.loads(CONFIG.read_text()) if CONFIG.exists() else {}


output_lock = threading.Lock()


def emit(msg):
    with output_lock:
        print(json.dumps(msg, separators=(',', ':')), flush=True)


def ack(i, **result):
    emit({'id': i, 'result': result})


def reject(i, code=-32602):
    if i is not None:
        emit({'id': i, 'error': {'code': code, 'message': 'fixture request rejected'}})


def note(method, **params):
    emit({'method': method, 'params': params})


def count(action, thread=None, turn=None, **settings):
    # Independent side effects, no prompts, paths, credentials, or raw frames.
    fd = os.open(LOG, os.O_WRONLY | os.O_CREAT | os.O_APPEND | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, 'a') as f:
        f.write(json.dumps(dict(action=action, thread=thread, turn=turn, **settings)) + '\n')
        f.flush()
        os.fsync(f.fileno())


def uid():
    import uuid
    return str(uuid.uuid4())


def path(tid):
    import uuid
    if str(uuid.UUID(tid)) != tid:
        raise ValueError()
    p = DB / (tid + '.json')
    if p.is_symlink():
        raise ValueError()
    return p


def save(t):
    p = path(t['id'])
    tmp = p.with_suffix('.' + uid())
    with tmp.open('x') as f:
        json.dump(t, f)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, p)


def read(tid):
    t = json.loads(path(tid).read_text())
    if t.get('_processLocalRun') and tid not in local_runs:
        t['status'] = dict(type='idle')
    return t


def cwd(v):
    p = Path(v).resolve(strict=True)
    if not p.is_dir() or not p.is_relative_to(ROOT):
        raise ValueError()
    return str(p)


def now():
    return int(time.time() * 1000)


def public(t, turns):
    return {k: (v if turns else []) if k == 'turns' else v
            for k, v in t.items() if not k.startswith('_')}


def apply_readback(out, turns, mode):
    if not mode:
        return out
    if mode == 'wrong-branch':
        # Keep cursor, input and turn IDs; the prior root fingerprint changes.
        out = dict(out, sessionId='6c55d92b-c8a9-4e17-8000-0123456789ac')
    if not turns or not out['turns']:
        return out
    import copy
    out = copy.deepcopy(out)
    turn = out['turns'][0]
    if mode == 'held-flush':
        (HOME / 'reader-waiting').touch()
        deadline = time.monotonic() + 8
        while not (HOME / 'release-reader').exists():
            if time.monotonic() >= deadline:
                (HOME / 'gate-timed-out').touch()
                raise TimeoutError('readback gate was not released')
            time.sleep(0.01)
    if mode in ('pending-flush', 'held-flush'):
        out['turns'] = []
    elif mode == 'wrong-thread':
        out['id'] = '6c55d92b-c8a9-4e17-8000-0123456789ab'
    elif mode == 'wrong-turn':
        turn['id'] = 'unrelated-turn'
    elif mode == 'duplicate':
        turn['items'].append(dict(turn['items'][0], id='second-user'))
    elif mode == 'wrong-position':
        out['turns'].insert(0, dict(turn, id='earlier-turn'))
    elif mode in ('different-prefix', 'different-input'):
        part = turn['items'][0]['content'][0]
        s = part['text']
        part['text'] = ('X' + s[1:]) if mode == 'different-prefix' else (s[:-1] + 'X')
    return out


def page(rows, p):
    cursor = p.get('cursor')
    if cursor and not re.fullmatch('page:[0-9]+', cursor):
        raise ValueError()
    n = int(cursor[5:]) if cursor else 0
    limit = min(p.get('limit') or 100, cfg().get('pageSize', 100))
    if limit < 1 or n > len(rows):
        raise ValueError()
    end = n + limit
    return dict(data=rows[n:end], nextCursor=f'page:{end}' if end < len(rows) else None)


def models():
    for i, name in enumerate(['codex-fixture', 'codex-fixture-mini']):
        yield dict(id=name, model=name, displayName=name, description='offline fixture',
                   isDefault=i == 0, hidden=False, inputModalities=['text', 'image'],
                   defaultReasoningEffort='medium', supportedReasoningEfforts=[
                       dict(reasoningEffort=e, description=e) for e in ('low', 'medium', 'high')])


def item_event(t, turn, item, started=False):
    key = 'startedAtMs' if started else 'completedAtMs'
    note('item/started' if started else 'item/completed', threadId=t['id'],
         turnId=turn['id'], item=item, **{key: now()})


def user_item(p):
    parts = p['input']
    if not isinstance(parts, list) or not parts:
        raise ValueError()
    for part in parts:
        if part.get('type') == 'text':
            if not isinstance(part.get('text'), str):
                raise ValueError()
        elif part.get('type') != 'image' or not isinstance(part.get('url'), str):
            raise ValueError()
    # The app server is not an idempotency service. Assign native IDs.
    return dict(id=uid(), type='userMessage', content=parts)


def wait_for_release(name, timeout=5, interval=0.005):
    until = time.monotonic() + timeout
    while not (HOME / name).exists() and time.monotonic() < until:
        time.sleep(interval)


def live_progress(t, turn, count, burst=False):
    if burst == 'gated':
        wait_for_release('release-burst')
    for n in range(count):
        if not burst and n % 8 == 0:
            time.sleep(0.01)  # exercise the display window, not RPC saturation
        msg = dict(id=uid(), type='agentMessage', text='', phase='commentary')
        item_event(t, turn, msg, True)
        msg['text'] = f'progress {n}' if count > 1 else 'steer received'
        turn['items'].append(msg)
        item_event(t, turn, msg)
    save(t)
    note('thread/tokenUsage/updated', threadId=t['id'], turnId=turn['id'],
         tokenUsage=dict(last=dict(totalTokens=count)))


def prior_completions(tid, ids):
    for turn_id in ids:
        note('turn/completed', threadId=tid, turn=dict(id=turn_id, status='completed'))


def finish(t, turn, status='completed', compact=False):
    if status == 'completed' and not compact:
        if cfg().get('opaqueFileResult'):
            turn['items'].append(dict(id=uid(), type='futureFileMeta', payload='PRIVATE_OPAQUE_SENTINEL'))
        msg = dict(id=uid(), type='agentMessage', text='')
        item_event(t, turn, msg, True)
        for delta in ['fixture ', 'answer']:
            note('item/agentMessage/delta', threadId=t['id'], turnId=turn['id'],
                 itemId=msg['id'], delta=delta)
            msg['text'] += delta
        turn['items'].append(msg)
        item_event(t, turn, msg)
    turn['status'] = status
    t['status'] = dict(type='idle')
    if status == 'failed' and cfg().get('stickyError'):
        t['status'] = dict(type='systemError')
        t['_processLocalRun'] = True
        local_runs.add(t['id'])  # Also keep a failed compaction sticky in this writer.
        note('thread/status/changed', threadId=t['id'], status=t['status'])
    t['updatedAt'] = now() // 1000
    save(t)
    if cfg().get('withholdTerminal'):
        # Durable native result, no terminal frame delivered before shutdown.
        return
    note('turn/completed', threadId=t['id'], turn=turn)
    if replay := cfg().get('replayStartAfterEnd'):
        note('turn/started', threadId=t['id'], turn=dict(id=replay, status='inProgress'))
    note('thread/status/changed', threadId=t['id'], status=t['status'])


REQUESTS = {'command': 'item/commandExecution/requestApproval',
            'file': 'item/fileChange/requestApproval', 'input': 'item/tool/requestUserInput',
            'permissions': 'item/permissions/requestApproval',
            # Managed-network host approval offering only one-time accept.
            'network': 'item/commandExecution/requestApproval'}


def requested_permissions(t):
    perms = {'network': {'enabled': True}}
    if cfg().get('pathPermissions'):
        perms['fileSystem'] = {'read': [t['cwd'] + '/a'], 'write': [t['cwd'] + '/b'],
                               'entries': [{'access': 'deny', 'path': {'type': 'path', 'path': t['cwd'] + '/b/private'}}]}
    return perms


def patch_update(t, turn, item, path):
    item['changes'] = [dict(kind=dict(type='update'), path=path, diff='-fixture\n+updated')]
    save(t)
    note('item/fileChange/patchUpdated', threadId=t['id'], turnId=turn['id'],
         itemId=item['id'], changes=item['changes'])


def failed_turn(t, turn):
    # Raw diagnostics may be long and sensitive, both on the wire and at rest.
    message = 'SYNTHETIC_PRIVATE_DIAGNOSTIC' * 512
    item = dict(id=uid(), type='mcpToolCall', server='fixture', tool='example',
                arguments={}, status='inProgress')
    item_event(t, turn, item, True)
    item.update(error={'message': message}, status='failed')
    turn['items'].append(item)
    item_event(t, turn, item)
    turn['error'] = {'message': message, 'codexErrorInfo': None, 'additionalDetails': None}
    note('error', error=turn['error'], threadId=t['id'], turnId=turn['id'], willRetry=False)
    finish(t, turn, 'failed')


def ask_mcp(t, turn, mode, create=None):
    # Go plays the HTTP client. Keep the native turn open until interrupted.
    server = 'other' if mode == 'other' else mcp_names[t['id']]
    args = dict(questions=[dict(question='Color?', options=['red', 'blue'])])
    item = dict(id='call_ask', type='mcpToolCall', server=server, tool='ask_question', environmentId=None,
                status='inProgress', arguments=args)
    if mode == 'direct' and create is not None:
        item.update(tool='create_subagent', arguments=create)
    item_event(t, turn, item, True)
    if mode == 'approval':
        # Codex 0.177.1 sends no itemId on this request.
        rid = 0
        pending[rid] = (t['id'], turn['id'], 'mcp', item['id'], [])
        meta = dict(codex_approval_kind='mcp_tool_call', persist=['session', 'always'], tool_name=item['tool'],
                    tool_description='Ask the user', tool_params=args,
                    tool_params_display=[dict(name='questions', value=args['questions'], display_name='questions')])
        params = dict(threadId=t['id'], turnId=turn['id'], serverName=server,
                      environmentId=None, mode='form', _meta=meta,
                      message='Allow ask_question?', requestedSchema=dict(type='object', properties={}))
        different = dict(questions=[dict(args['questions'][0], multiSelect=False)])
        for i, bad in enumerate([dict(params, threadId=uid()), dict(params, turnId=uid()),
                                 dict(params, _meta=dict(meta, tool_params=different))], 1):
            pending[i] = (t['id'], turn['id'], 'stale-mcp', item['id'], [])
            emit(dict(id=i, method='mcpServer/elicitation/request', params=bad))
        emit(dict(id=rid, method='mcpServer/elicitation/request', params=params))


def ask(t, turn, kinds):
    if not kinds:
        if cfg().get('failTurn'):
            failed_turn(t, turn)
        elif not cfg().get('holdTurn'):
            finish(t, turn)
        return
    kind, *rest = kinds
    rid = cfg().get('serverID', 'server:' + uid())  # numeric collision / illegal reuse fixture
    item = dict(id=uid(), type='commandExecution', command='fixture action', cwd=t['cwd'],
                commandActions=[], status='inProgress') if kind == 'command' else None
    if kind == 'file':
        item = dict(id=uid(), type='fileChange', changes=[dict(kind=dict(type='add'), path='example.txt', diff='+fixture')], status='inProgress')
    if item:
        turn['items'].append(item)
        save(t)
        item_event(t, turn, item, True)
    if kind == 'command' and cfg().get('burstOutput'):
        for delta in 'xy' * 256:
            note('item/commandExecution/outputDelta', threadId=t['id'], turnId=turn['id'],
                 itemId=item['id'], delta=delta)
    if kind == 'command' and cfg().get('streamWhilePending'):
        # Until this request is answered, thread/read cannot supply the assistant
        # or tool output. Deliver deliberately misattributed deltas alongside them.
        msg = dict(id=uid(), type='agentMessage', text='')
        item_event(t, turn, msg, True)
        coords = dict(threadId=t['id'], turnId=turn['id'])
        for bad in [dict(coords, itemId=turn['items'][0]['id']),
                    dict(coords, itemId=msg['id'], threadId=uid()),
                    dict(coords, itemId=msg['id'], turnId=uid())]:
            note('item/agentMessage/delta', **bad, delta='UNATTRIBUTED_STREAM_SENTINEL')
        preview = dict(id=uid(), type='agentMessage', text='ephemeral progress')
        item_event(t, turn, preview, True)  # Intentionally absent from settled history.
        note('item/agentMessage/delta', **coords, itemId=msg['id'], delta='provisional answer')
        note('item/commandExecution/outputDelta', **coords, itemId=item['id'], delta='progress output')
        note('thread/tokenUsage/updated', **coords, tokenUsage={'last': {'totalTokens': 321, 'inputTokens': 298, 'outputTokens': 23}, 'modelContextWindow': 8192})
        note('model/rerouted', **coords, fromModel='codex-fixture', toModel='codex-fixture-mini')
        msg['text'] = 'provisional answer'
        t['_streamItem'] = msg
        save(t)
    params = dict(threadId=t['id'], turnId=turn['id'], itemId=item['id'] if item else uid())
    if kind == 'input':
        if 'inputQuestions' in cfg():
            questions = json.loads(json.dumps(cfg()['inputQuestions']))
        else:
            questions = [dict(id='choice', header='Fixture', question='Which?')]
            if cfg().get('isOther'):
                questions[0]['isOther'] = True
            if cfg().get('choiceOptions'):
                questions[0]['options'] = [dict(label=x, description='') for x in ('one', 'two')]
            if cfg().get('multipleQuestions'):
                questions.append(dict(id='reason', header='Reason', question='Why?'))
        params['questions'] = questions
        blocking = cfg().get('inputBlocking', True)
        if blocking is not None:
            params['isBlocking'] = bool(blocking)
        if 'answerTimeoutMs' in cfg():
            params['autoResolutionMs'] = cfg()['answerTimeoutMs']
    else:
        params['startedAtMs'] = now()
        if kind in ('command', 'permissions'):
            params['cwd'] = t['cwd']
        if kind == 'command':
            params['command'] = item['command']
        if kind == 'permissions':
            params['permissions'] = requested_permissions(t)
        if kind == 'network':
            params.update(kind='command', environmentId='local', reason='Connect to packages.example.org',
                          networkApprovalContext=dict(host='packages.example.org', protocol='https'),
                          availableDecisions=['accept', 'cancel'])
        if cfg().get('localDecisions') and kind in ('command', 'permissions'):
            # Codex 0.177.1 local approval shape (no decline offered).
            params['environmentId'] = 'local'
            if kind == 'command':
                amendment = item['command'].split()
                params.update(kind='command', commandActions=[dict(type='unknown', command=item['command'])],
                              proposedExecpolicyAmendment=amendment,
                              availableDecisions=['accept', dict(acceptWithExecpolicyAmendment=dict(execpolicy_amendment=amendment)), 'cancel'])
        if kind == 'command' and (scope := cfg().get('sessionApproval')):
            params.update(kind='command', environmentId='local', availableDecisions=['accept', 'acceptForSession', 'decline'])
            if scope == 'host':
                del params['command'], params['cwd']
                host = 'packages.example.org'
                amendment = dict(host=host, action='allow')
                params.update(approvalId=uid(), reason='Connect to ' + host,
                              networkApprovalContext=dict(host=host, protocol='https'),
                              proposedNetworkPolicyAmendments=[amendment],
                              availableDecisions=['accept', 'acceptForSession',
                                                  dict(applyNetworkPolicyAmendment=dict(network_policy_amendment=amendment)), 'cancel'])
    if cfg().get('unsupportedRequest'):
        if kind == 'input':
            params['questions'][0]['isSecret'] = True
        elif kind == 'file':
            params['grantRoot'] = 'ambiguous-relative-root'
        else:
            params['environmentId'] = 'remote-environment'
    if kind == 'file' and cfg().get('patchBeforeRequest'):
        patch_update(t, turn, item, 'updated.txt')
    pending[rid] = (t['id'], turn['id'], kind, params['itemId'], rest)
    blocked = cfg().get('blockApprovalRead')
    if blocked:
        # Linux test only. Leave no space for even a short approval frame.
        import fcntl
        fd = os.open('/proc/self/fd/0', os.O_WRONLY | os.O_NONBLOCK)
        with os.fdopen(fd, 'wb', buffering=0) as pipe:
            size = fcntl.fcntl(fd, fcntl.F_GETPIPE_SZ)
            if pipe.write(b' ' * size) != size:
                raise RuntimeError('fixture did not fill approval pipe')
    emit(dict(id=rid, method=REQUESTS[kind], params=params))
    if blocked:
        wait_for_release('resume-approval-read')


def answer(frame):
    rid = frame['id']
    if rid not in pending:
        count('unexpected-answer')
        return
    tid, turnid, kind, itemid, rest = pending.pop(rid)
    t = read(tid)
    turn = t['turns'][-1]
    if turn['id'] != turnid or turn['status'] != 'inProgress':
        return
    r = frame.get('result') or {}
    # Count exact wire replies, not just a truthy decision. Never log answer bodies.
    if kind == 'stale-mcp':
        return count('mcp-rejected' if 'error' in frame else 'invalid-answer')
    if kind == 'mcp':
        if 'error' not in frame and r == dict(action='accept', content={}):
            count('mcp-accepted', tid, turnid)
        elif 'error' not in frame and r in (dict(action='decline', content=None), dict(action='cancel', content=None)):
            count('mcp-declined', tid, turnid)
        else:
            count('invalid-answer')
        return note('serverRequest/resolved', requestId=rid, threadId=tid)
    perms = requested_permissions(t)
    if kind == 'input' and 'expectedAnswers' in cfg():
        want = {k: {'answers': v} for k, v in cfg()['expectedAnswers'].items()}
        ok = r == {'answers': want}
    else:
        choices = (r.get('answers') or {}).get('choice', {}).get('answers')
        ok = (kind == 'input' and isinstance(choices, list) and len(choices) == 1 and
              ('expectedInput' not in cfg() or choices == [cfg()['expectedInput']]) and r == {'answers': {'choice': {'answers': choices}}} or
              kind == 'permissions' and r == {'permissions': perms, 'scope': 'turn'} or
              kind in ('command', 'file', 'network') and r == {'decision': 'accept'})
    if kind == 'command' and cfg().get('sessionApproval') and r == {'decision': 'acceptForSession'}:
        count('command-session', tid, turnid)
        ok = True
    deny = 'cancel' if kind == 'network' or kind == 'command' and (cfg().get('localDecisions') or cfg().get('sessionApproval') == 'host') else 'decline'
    if 'error' in frame:
        count(kind + '-rpc-error', tid, turnid)
    elif not ok and r != ({'answers': {}} if kind == 'input' else
            {'permissions': {}, 'scope': 'turn'} if kind == 'permissions' else {'decision': deny}):
        count('invalid-answer')
    count(kind + ('-accepted' if ok else '-denied'), tid, turnid)
    if turnid in turn_acks:
        ack(turn_acks.pop(turnid), turn=dict(turn, items=[], itemsView='notLoaded'))
    note('serverRequest/resolved', requestId=rid, threadId=tid)
    if kind in ('command', 'file'):
        item = next(i for i in turn['items'] if i['id'] == itemid)
        item['status'] = 'completed' if ok else 'declined'
        if msg := t.pop('_streamItem', None):
            turn['items'].extend([msg, dict(id=uid(), type='reasoning', summary=['visible summary'], content=['PRIVATE_REASONING_SENTINEL'])])
            item_event(t, turn, msg)
        if kind == 'command' and ok:
            item['aggregatedOutput'] = 'fixture output'
            note('item/commandExecution/outputDelta', threadId=tid, turnId=turnid,
                 itemId=itemid, delta='x' * (1 << 20) if cfg().get('burstOutput') else item['aggregatedOutput'])
        item_event(t, turn, item)
        save(t)
    if ok:
        ask(t, turn, rest)
    else:
        finish(t, turn, 'interrupted')


def handle(frame):
    global initialized
    m = frame.get('method')
    i = frame.get('id')
    p = frame.get('params') or {}
    if m is None:
        return answer(frame)
    conf = cfg()
    # Record attempts before validation, including requests the fixture rejects.
    if m == 'initialize' and (p.get('capabilities') or {}).get('experimentalApi'):
        count('experimentalInitialize')
    if m == 'thread/start' and p.get('ephemeral'):
        count('ephemeralStart')
    if m == 'thread/name/set':
        count(m)
        return reject(i, -32601)
    if m == 'initialize' and initialized == 0 and p['clientInfo']['name']:
        initialized = 1
        return ack(i, codexHome='/' if conf.get('wrongHome') else str(HOME), platformFamily='unix', platformOs='linux', userAgent='fixture/0.153.2')
    if m == 'initialized' and initialized == 1 and i is None:
        initialized = 2
        return
    if initialized != 2:
        return reject(i)
    if conf.get('mcp') and m not in ('thread/start', 'thread/resume') and isinstance(p, dict) and isinstance(p.get('config'), dict) and 'mcp_servers' in p['config']:
        count('unexpected-mcp-config')
    if m in ('model/list', 'thread/list', 'thread/loaded/list', 'thread/read', 'thread/resume', 'thread/turns/list', 'thread/items/list'):
        count(m)
    if m == 'turn/start' and 'expectStart' in conf:
        parts = p.get('input') or []
        count('startAttempt', p.get('threadId'), model=p.get('model'), effort=p.get('effort'),
              matches=len(parts) == 1 and parts[0].get('text') == conf['expectStart'])
    if m in conf.get('unavailable', []):
        return reject(i, -32601)
    if m == 'thread/loaded/list':
        ids = sorted(loaded)
        if conf.get('childStatus'):
            ids.append('child')
        return ack(i, **page(ids, p))
    if m == 'thread/read' and p['threadId'] == 'child' and conf.get('childStatus'):
        if conf.get('activateDuringRead'):
            note('thread/status/changed', threadId='child', status=dict(type='active'))
        return ack(i, thread=dict(id='child', status=dict(type=conf['childStatus'])))
    if m == 'model/list':
        if delay := conf.get('modelListDelay'):
            time.sleep(delay)
        return ack(i, **page([r for r in models() if r['model'] != conf.get('removedModel')], p))
    if m == 'config/read':
        cwd(p['cwd'])
        return ack(i, config={'model': 'codex-fixture', 'model_context_window': conf.get('contextWindow', 65536)}, origins={})
    if m == 'thread/list':
        rows = []
        for file in DB.glob('*.json'):
            t = read(file.stem)
            cwds = p.get('cwd')
            if cwds and t['cwd'] not in (cwds if isinstance(cwds, list) else [cwds]):
                continue
            if bool(t['_archived']) != bool(p.get('archived')):
                continue
            if p.get('sourceKinds') and t['source'] not in p['sourceKinds']:
                continue
            if p.get('modelProviders') and t['modelProvider'] not in p['modelProviders']:
                continue
            rows.append(public(t, False))
        rows.sort(key=lambda t: (t['createdAt'], t['id']), reverse=p.get('sortDirection') != 'asc')
        return ack(i, **page(rows, p))
    if m == 'thread/start':
        if p.get('ephemeral'):
            return reject(i)
        if p.get('model') and p['model'] not in [x['model'] for x in models()]:
            return reject(i)
        tid = uid()
        t = dict(id=tid, sessionId=tid, projectId=None, cliVersion='0.153.2', preview='',
                 createdAt=now() // 1000, updatedAt=now() // 1000, cwd=cwd(p.get('cwd') or os.getcwd()),
                 source=conf.get('source', 'appServer'), status=dict(type='idle'), ephemeral=False,
                 turns=[], historyMode=conf.get('historyMode', 'legacy'), modelProvider='openai', _archived=bool(conf.get('archived')), _model=p.get('model') or 'codex-fixture')
        if conf.get('nativeName'):
            t['name'] = conf['nativeName']
        save(t)
        count('create', tid)
        if conf.get('remoteControlStatus'):
            note('remoteControl/status/changed', status='disabled')
    elif m == 'fixture/patch':
        t = read(p['threadId'])
        turn = t['turns'][-1]
        item = next(it for it in turn['items'] if it['id'] == p['itemId'])
        patch_update(t, turn, item, p['path'])
        return ack(i)
    elif m == 'fixture/hold':
        held.append((i, p))
        return
    elif m == 'fixture/release':
        while held:
            h, value = held.pop()
            ack(h, value=value)
        return ack(i)
    elif m == 'fixture/flood':
        for index in range(p.get('count', 4200)):
            note('fixture/event', index=index)
        return ack(i)
    elif m == 'fixture/final':
        for index in range(32):
            note('fixture/event', index=index)
        note('turn/completed', turn={'id': 'last', 'status': 'completed'})
        ack(i, value='last')
        os._exit(0)
    elif m == 'fixture/oversize':
        print('x' * (17 << 20), flush=True)
        return
    elif m == 'fixture/block':
        ack(i)
        time.sleep(300)  # Test blocked pipe cancellation; harness owns this process.
        return
    elif m == 'fixture/wrongId':
        return ack(i + 10000)
    elif m == 'fixture/bad':
        print('{"id":99999999,"result":{},"result":{}}', flush=True)
        return
    elif m == 'fixture/remoteError':
        print('sensitive stderr', file=sys.stderr, flush=True)
        return emit({'id': i, 'error': {'code': -32601, 'message': 'sensitive error', 'data': 'sensitive data'}})
    elif m == 'thread/read' and (failure := conf.get('readError')):
        # Test-only native refusal; {id} becomes the requested thread ID.
        return emit({'id': i, 'error': dict(failure, message=failure['message'].replace('{id}', p['threadId']))})
    elif not m.startswith(('thread/', 'turn/')):
        return reject(i, -32601)
    else:
        t = read(p['threadId'])
        tid = t['id']
    if m == 'thread/fork':
        last = p.get('lastTurnId')
        count(m, tid, last)
        if conf.get('rejectFork'):
            return reject(i, -32601)
        if not last or set(p) - {'threadId', 'lastTurnId', 'excludeTurns'}:
            return reject(i)
        end = next((n for n, turn in enumerate(t['turns'], 1) if turn['id'] == last), None)
        if not end or t['turns'][end - 1]['status'] == 'inProgress':
            return reject(i)
        if conf.get('ignoreForkCutoff'):
            end = len(t['turns'])
        parent, tid = tid, uid()
        t = dict(t, id=tid, sessionId=tid, forkedFromId=parent, status=dict(type='idle'),
                 turns=t['turns'][:end], createdAt=now() // 1000, updatedAt=now() // 1000,
                 source='appServer', _processLocalRun=False)
        if conf.get('wrongForkParent'):
            t['forkedFromId'] = uid()
        save(t)
        if conf.get('lostForkAck'):
            os._exit(44)
    if m in ('thread/start', 'thread/resume', 'thread/fork'):
        if conf.get('mcp') and m != 'thread/fork':
            # Opt-in private handoff only; never put the grant in t or count().
            servers = (p.get('config') or {}).get('mcp_servers', {})
            with (HOME / ('fixture-mcp-' + m.split('/')[1] + '.json')).open('x') as f:
                json.dump(servers, f)
            mcp_names[tid] = next(iter(servers), '')
        if conf.get('captureConfig') and m != 'thread/fork':
            raw_cfg = p.get('config') or {}
            safe_cfg = {k: v for k, v in raw_cfg.items() if k != 'mcp_servers'}
            servers = raw_cfg.get('mcp_servers')
            if isinstance(servers, dict) and servers:
                safe_cfg['has_mcp_servers'] = True
                safe_cfg['mcp_server_names'] = sorted(servers.keys())
            with (HOME / ('fixture-config-' + m.split('/')[1] + '.json')).open('w') as f:
                json.dump(safe_cfg, f)
        loaded.add(tid)
        include = m == 'thread/resume' or (m == 'thread/fork' and not p.get('excludeTurns'))
        thread = public(t, include)
        if m == 'thread/resume' and (n := conf.get('resumePriorCount')):
            # Exercise the resume frame without rebuilding a huge history on every read.
            thread['turns'] = [dict(id=f'prior-{j}', status='completed') for j in range(n)]
        return ack(i, thread=thread, cwd=t['cwd'], model=t['_model'],
                   modelProvider=t['modelProvider'], approvalPolicy='on-request', approvalsReviewer='user',
                   sandbox={'type': 'readOnly'}, reasoningEffort='medium')
    if m == 'thread/delete':
        count(m, tid)
        if failure := conf.get('deleteError'):
            return emit({'id': i, 'error': failure})
        while (HOME / 'hold-delete').exists():
            time.sleep(0.01)
        path(tid).unlink()
        if conf.get('dropDeleteReply'):
            sys.exit(0)
        ack(i)
        return note('thread/deleted', threadId=tid)
    if m == 'thread/read':
        if conf.get('announcePrior') and tid in loaded and not t['turns']:
            prior = dict(id=uid(), status='inProgress', items=[], itemsView='full')
            t['turns'].append(prior)
            note('turn/started', threadId=tid, turn=prior)
            finish(t, prior)
        while (HOME / 'hold-read').exists():
            time.sleep(0.01)
        if tid in background and (mode := conf.get('finishCommand')):
            source, turn_id, command = background[tid]
            if mode == 'matching':
                del background[tid]
            else:
                turn_id = uid()
            item_event(dict(id=source), dict(id=turn_id), dict(command, status='completed', exitCode=0))
        if delayed := ended_acks.pop(tid, None):
            req, mode = delayed
            turn = t['turns'][-1]
            if mode == 'reject':
                reject(req)
            else:
                if mode == 'second':
                    note('turn/started', threadId=tid, turn=dict(id=uid(), status='inProgress'))
                ack(req, turn=dict(id=uid() if mode == 'wrong' else turn['id'],
                                   status={'contradict': 'failed', 'inProgress': 'inProgress'}.get(mode, turn['status'])))
                if mode == 'exit':
                    os._exit(0)
        if conf.get('staleTerminalOnce') and tid in loaded and p.get('includeTurns') and t['turns']:
            last = t['turns'][-1]
            if last['status'] == 'completed' and last['id'] not in stale_reads:
                stale_reads.add(last['id'])
                last['status'] = 'inProgress'
        if conf.get('mismatchedStreamInput') and p.get('includeTurns') and t['turns']:
            # Readback does not match the acknowledged bytes. The correlated
            # assistant and tool notifications still arrive, but cannot unlock display.
            t['turns'][0]['items'][0]['content'] = [{'type': 'text', 'text': 'UNVERIFIED_INPUT_SENTINEL'}]
        if sessions := conf.get('headerSessions'):
            t.pop('sessionId')
            t['SessionID'] = sessions[history_pages.get(m, 0)]
            history_pages[m] = 1
        return ack(i, thread=apply_readback(public(t, p.get('includeTurns')), p.get('includeTurns'), conf.get('readback')))
    if m in ('thread/turns/list', 'thread/items/list'):
        if frames := conf.get('historyReplies', {}).get(m):
            # Raw result bytes let tests represent duplicate JSON keys.
            n = history_pages.get(m, 0)
            history_pages[m] = n + 1
            print('{"id":%d,"result":%s}' % (i, frames[min(n, len(frames) - 1)]), flush=True)
            return
        turns = t['turns']
        if m == 'thread/items/list':
            rows = [dict(turnId=u['id'], item=v) for u in turns if not p.get('turnId') or u['id'] == p['turnId'] for v in u['items']]
        else:
            view = 'summary' if conf.get('partialTurns') else p.get('itemsView') or 'summary'
            rows = [dict(u, itemsView=view, items=(u['items'] if view == 'full' else
                        [it for it in u['items'] if it['type'] == 'agentMessage'] if view == 'summary' else []))
                    for u in turns]
        if p.get('sortDirection', 'desc' if m == 'thread/turns/list' else 'asc') == 'desc':
            rows = rows[::-1]
        return ack(i, **page(rows, p))
    if tid not in loaded:
        return reject(i)
    if m == 'thread/inject_items':
        if conf.get('injection', 'unsupported') == 'unsupported':
            return reject(i, -32601)
        # ACK is always empty. Only the explicit 'readable' variant models
        # a server exposing an appended injection in a subsequent native read.
        if conf.get('injection') == 'readable':
            items = []
            for raw in p['items']:
                if raw.get('type') != 'message' or raw.get('role') != 'user':
                    return reject(i)
                parts = raw['content']
                if not parts or any(x.get('type') != 'input_text' or not isinstance(x.get('text'), str) for x in parts):
                    return reject(i)
                items.append(dict(id=uid(), type='userMessage', content=[dict(type='text', text=x['text']) for x in parts]))
            t['turns'].append(dict(id=uid(), items=items, itemsView='full', status='completed'))
        else:
            t.setdefault('_injected', []).extend(p['items'])
        save(t)
        count('inject', tid)
        if conf.get('injection') == 'lostAck':
            os._exit(42)
        return ack(i)
    if m == 'thread/compact/start' and t['status']['type'] == 'idle':
        if set(p) != {'threadId'} or conf.get('rejectCompact'):
            return reject(i)
        turn = dict(id=uid(), status='inProgress', items=[], itemsView='full')
        t['turns'].append(turn)
        t['status'] = dict(type='active', activeFlags=[])
        save(t)
        count(m, tid, turn['id'])
        if conf.get('lostTurnAck'):
            os._exit(43)
        if mode := conf.get('compactExit'):
            # Back up the adapter before the candidate turn reaches its pump.
            for n in range(70):
                note('thread/name/updated', threadId=tid, threadName=f'name {n}')
        elif not conf.get('completeBeforeCompactAck'):
            ack(i)
        note('thread/status/changed', threadId=tid, status=t['status'])
        prior_completions(tid, conf.get('beforeCompactIDs', []))
        if replay := conf.get('replayCompactStart'):
            note('turn/started', threadId=tid, turn=dict(id=replay, status='inProgress'))
            prior_completions(tid, [replay])
        note('turn/started', threadId=tid, turn=turn)
        prior_completions(tid, conf.get('afterStartedIDs', []))
        if mode == 'reject':
            reject(i)
            os._exit(0)
        if n := conf.get('preAckProgress'):
            live_progress(t, turn, n, True)
        item = dict(id=uid(), type='contextCompaction')
        item_event(t, turn, item, True)
        if not conf.get('holdTurn'):
            if not conf.get('failTurn'):
                turn['items'].append(item)
                item_event(t, turn, item)
            finish(t, turn, 'failed' if conf.get('failTurn') else 'completed', compact=True)
        if mode or conf.get('completeBeforeCompactAck'):
            ack(i)
            if mode:
                os._exit(0)
        return
    turn = (t['turns'] or [{}])[-1]
    if m == 'turn/start' and t['status']['type'] == 'idle':
        if p.get('model') and p['model'] not in [x['model'] for x in models()]:
            return reject(i)
        if replay := conf.get('replayCompletion'):
            count(m, tid, replay)
            prior_completions(tid, [replay])
            return ack(i, turn=dict(id=replay, status='inProgress'))
        if conf.get('repeatTerminal'):
            count('turn/start', tid, turn['id'])
            return ack(i, turn=turn)
        u = user_item(p)
        turn = dict(id=conf.get('startTurnId') or uid(), status='inProgress', items=[u], itemsView='full')
        t['turns'].append(turn)
        local_runs.add(tid)
        t['_processLocalRun'] = bool(conf.get('processLocalRun'))
        t['status'] = dict(type='active', activeFlags=[])
        save(t)
        count('turn/start', tid, turn['id'], model=p.get('model') or t['_model'],
              effort=p.get('effort') if p.get('effort') in ('low', 'medium', 'high') else None)
        if conf.get('lostTurnAck'):
            os._exit(43)
        if early := conf.get('beforeStartAckTerminal'):
            note('turn/completed', threadId=tid, turn=early)
        if mode := conf.get('startAckAfterEnd'):
            ended_acks[tid] = (i, mode)
        elif conf.get('approvalBeforeAck') and conf.get('requests'):
            turn_acks[turn['id']] = i
        else:
            ack(i, turn=dict(turn, items=[], itemsView='notLoaded'))  # Not a user item receipt.
        note('thread/status/changed', threadId=tid, status=t['status'])
        prior_completions(tid, conf.get('beforeStartedIDs', []))
        note('turn/started', threadId=tid, turn=turn)
        prior_completions(tid, conf.get('afterStartedIDs', []))
        item_event(t, turn, u, True)
        item_event(t, turn, u)
        if conf.get('backgroundCommand'):
            command = dict(id=uid(), type='commandExecution', command='fixture', cwd=t['cwd'],
                           commandActions=[], status='inProgress')
            source = 'child' if conf.get('childCommand') else tid
            background[tid] = (source, turn['id'], command)
            item_event(dict(id=source), turn, command, True)
        for n in range(conf.get('liveTools', 0)):
            item = dict(id=uid(), type='commandExecution', command=f'fixture tool {n}',
                        cwd=t['cwd'], commandActions=[], status='inProgress')
            item_event(t, turn, item, True)
            item.update(status='completed', exitCode=0, aggregatedOutput='x' * (1 << 20))
            turn['items'].append(item)
            item_event(t, turn, item)
        if conf.get('liveProgress'):
            live_progress(t, turn, conf['liveProgress'], conf.get('liveBurst'))
            if conf.get('liveBurst'):
                count('burst/finished', tid, turn['id'])
        if conf.get('mcp') in ('approval', 'direct', 'other'):
            return ask_mcp(t, turn, conf['mcp'], conf.get('mcpCreate'))
        if conf.get('userMCPTool'):
            item = dict(id=uid(), type='mcpToolCall', server='custom_srv', tool='lookup', environmentId=None,
                        status='inProgress', arguments={'q': 'test'})
            item_event(t, turn, item, True)
            item['status'] = 'completed'
            turn['items'].append(item)
            item_event(t, turn, item)
        ask(t, turn, conf.get('requests', []))
        if conf.get('exitAfterRequest'):
            note('serverRequest/resolved', requestId=next(iter(pending)), threadId=tid)
            finish(t, turn)
            os._exit(0)
        return
    if m == 'turn/steer' and turn.get('status') == 'inProgress' and p['expectedTurnId'] == turn['id']:
        u = user_item(p)
        turn['items'].append(u)
        save(t)
        count('turn/steer', tid, turn['id'])
        prior_completions(tid, conf.get('beforeSteerAckIDs', []))
        if conf.get('steerConflict'):
            return ack(i, turnId=turn['id'], **conf['steerConflict'])
        if n := conf.get('preAckProgress'):
            live_progress(t, turn, n, True)
        if conf.get('completeBeforeSteerAck'):
            finish(t, turn, 'failed' if conf.get('failTurn') else 'completed')
            if conf.get('holdSteerAck'):
                # The event reader confirms the terminal turn via thread/read
                # before publishing it. Keep serving reads while withholding ACK.
                def release_ack():
                    wait_for_release('release-steer-ack', 8, 0.01)
                    ack(i, turnId=turn['id'])
                threading.Thread(target=release_ack, daemon=True).start()
                return
            return ack(i, turnId=turn['id'])
        ack(i, turnId=turn['id'])
        item_event(t, turn, u, True)
        item_event(t, turn, u)
        if conf.get('liveProgress'):
            live_progress(t, turn, 1)
        return
    if m == 'turn/interrupt' and turn.get('status') == 'inProgress' and p['turnId'] == turn['id']:
        count('turn/interrupt', tid, turn['id'])
        if conf.get('lostInterruptAck'):
            finish(t, turn, 'interrupted')
            os._exit(0)
        if n := conf.get('preAckProgress'):
            live_progress(t, turn, n, True)
        ack(i)
        for rid, q in list(pending.items()):
            if q[:2] == (tid, turn['id']):
                del pending[rid]
                note('serverRequest/resolved', requestId=rid, threadId=tid)
        if conf.get('ackOnWithdrawal') and turn['id'] in turn_acks:
            ack(turn_acks.pop(turn['id']), turn=dict(turn, items=[], itemsView='notLoaded'))
        return finish(t, turn, 'interrupted')
    reject(i)


for line in sys.stdin:
    try:
        frame = json.loads(line)
    except ValueError:
        continue
    try:
        handle(frame)
    except (ValueError, TypeError, KeyError, FileNotFoundError):
        reject(frame.get('id'))
