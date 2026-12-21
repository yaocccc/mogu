#!/usr/bin/env python3
"""Deterministic pi JSONL fixture. No imports/calls to pi, models or tools."""
import json
import os
import pathlib
import re
import sys
import threading
import time
import uuid

ROOT = pathlib.Path(os.environ['MOGU_TEST_DIR'])
PID = os.getpid()
LOCK = threading.Lock()
STOP = threading.Event()
RPC_OVERRIDES = ROOT / 'proxy.json' if os.getenv('MOGU_TEST_RPC_OVERRIDES') == '1' else None
if RPC_OVERRIDES:
    stats_calls = 0
    held_stats = {}
    STATS_REPLY_LOCK = threading.Lock()
ABORT_BARRIER = os.getenv('MOGU_TEST_ABORT_BARRIER') == '1'
CONTEXT = None
if os.getenv('MOGU_TEST_CONTEXT') == '1':
    fixture = pathlib.Path(__file__).with_name('fixtures') / 'context.json'
    CONTEXT = json.loads(fixture.read_text())
abort_settled = threading.Event()
THINKING = 'medium'
FAST_LEVELS = ['normal', 'fast', 'ultrafast']
# The persistent extension must not switch the model provider.
CODEX = ROOT / 'codex.json'
CODEX_TEST = os.getenv('MOGU_TEST_FAST') == 'persistent'
SAVED = pathlib.Path(os.getenv('PI_CODING_AGENT_DIR', ROOT / 'agent')) / 'codex-fast.json'
pending_save = pending_speed = None
FAST_TEST = os.getenv('MOGU_TEST_FAST') == '1'
PROVIDER = 'openai-codex' if FAST_TEST else 'test'
thinking_events = 0
BUSY = False
LEVELS = ['off', 'low', 'medium', 'high']
# Like Pi's catalog: reasoning models get the standard levels by default and
# null disables one; xhigh/max would need an explicit entry.
MODELS = [{'id': id, 'name': id, 'provider': PROVIDER, 'contextWindow': CONTEXT['contextWindow'] if CONTEXT else 200000,
           'input': ['text', 'image'], 'reasoning': True,
           'thinkingLevelMap': {'off': 'off', 'minimal': None, 'low': 'low', 'medium': 'medium', 'high': 'high'}}
          for id in ('fixture-model', 'fixture-second')]


def model_levels(model):
    return [level for level, value in model['thinkingLevelMap'].items() if value is not None]


def switch_thinking(model):
    # Pi re-derives the level on set_model, e.g. from a per-model default.
    # model-thinking (JSON {model id: level}) opts in; absent keeps it.
    path = ROOT / 'model-thinking'
    if path.exists():
        return json.loads(path.read_text()).get(model['id'], THINKING)
    return THINKING
MODEL = MODELS[0]
ENTRIES = []
STATE_LOCK = threading.RLock()
SESSION_FILE = ROOT / f'{PID}.jsonl'
SESSION_ID = str(PID)
if '--session' in sys.argv:
    SESSION_FILE = pathlib.Path(sys.argv[sys.argv.index('--session') + 1]).resolve()
    if not SESSION_FILE.is_relative_to(ROOT.resolve()):
        raise ValueError('fixture sessions must stay inside MOGU_TEST_DIR')


def persist(item):
    with SESSION_FILE.open('a', encoding='utf-8') as target:
        target.write(json.dumps(item) + '\n')


def log(kind, **data):
    record = json.dumps(dict(kind=kind, pid=PID, **data)) + '\n'
    fd = os.open(ROOT / 'wire.jsonl', os.O_APPEND | os.O_CREAT | os.O_WRONLY, 0o600)
    try:
        os.write(fd, record.encode())
    finally:
        os.close(fd)


def emit(event):
    with LOCK:
        print(json.dumps(event), flush=True)
    log('event', event=event)


def settings(path):
    try:
        return json.loads(path.read_text())
    except (OSError, ValueError):
        return {}


def override_state(data):
    cfg = settings(RPC_OVERRIDES)
    data.update(cfg.get('state', {}))
    if 'flood' in cfg:
        count = cfg.pop('flood')
        tmp = RPC_OVERRIDES.with_suffix('.tmp')
        tmp.write_text(json.dumps(cfg))
        tmp.replace(RPC_OVERRIDES)
        # Flush the entire burst before the response, without journaling each frame.
        with LOCK:
            for i in range(count):
                print(json.dumps({'type': 'mogu_fixture_noise', 'index': i}), flush=True)
        log('flood', count=count)


def stats_status(key, number):
    emit({'type': 'extension_ui_request', 'method': 'setStatus', 'statusKey': key, 'statusText': str(number)})


def reply_stats(number, response):
    # The next query can arrive as soon as the control thread flushes this reply.
    with STATS_REPLY_LOCK:
        emit(response)
        stats_status('stats-reply', number)


def startup_level():
    saved = settings(SAVED)
    if saved.get('level') in FAST_LEVELS:
        return saved['level']
    if saved.get('ultrafast'):
        return 'ultrafast'
    return 'fast' if saved.get('fast') else 'normal'


FAST_LEVEL = startup_level() if CODEX_TEST else 'normal'


def rpc_response(request, reply):
    return {'type': 'extension_ui_request', 'method': 'notify',
            'message': 'pi-ui:rpc:v1:' + json.dumps(dict(id=request['id'], **reply))}


def speed_reply(request, cfg):
    global FAST_LEVEL
    mode = cfg.get('mode')
    method = request['method']
    level = (request.get('params') or {}).get('level')
    if mode == 'missing' or (mode == 'noapply' and method == 'codex-fast.apply'):
        return {'error': {'code': 'unavailable', 'message': 'Extension method unavailable: ' + method}}
    if mode == 'badget' and method == 'codex-fast.get':
        return {'error': {'code': 'broken', 'message': 'get failed'}}
    if mode == 'readonly' and method == 'codex-fast.set':
        return {'error': {'code': 'save-failed', 'message': 'disk readonly'}}
    if method in ('codex-fast.apply', 'codex-fast.set'):
        if CODEX_TEST and level not in FAST_LEVELS:
            return {'error': {'code': 'invalid-level', 'message': 'Invalid Codex level: ' + str(level)}}
        FAST_LEVEL = level
        if not CODEX_TEST:
            log('speed_write', method=method, level=level)
        if method == 'codex-fast.set':
            if CODEX_TEST:
                SAVED.parent.mkdir(parents=True, exist_ok=True)
            SAVED.write_text(json.dumps({'level': level}))
            if CODEX_TEST:
                fact = {'name': 'codex.settings-saved', 'data': {'level': level}}
                emit({'type': 'extension_ui_request', 'method': 'notify', 'message': 'pi-goui:event:v1:' + json.dumps(fact)})
    return {'result': {'level': FAST_LEVEL, 'levels': FAST_LEVELS}}


def codex_request(command, request):
    global pending_save
    cfg = settings(CODEX)
    method = request['method']
    handled = {'type': 'response', 'command': 'prompt', 'id': command.get('id'), 'success': True,
               'data': {'disposition': 'handled'}}

    def complete():
        emit(rpc_response(request, speed_reply(request, cfg)))
        emit(handled)

    if method in cfg.get('hang', []):
        emit(handled)  # No correlated reply or mutation.
    elif method == 'codex-fast.set' and cfg.get('holdSave'):
        # Unlike MOGU_TEST_HOLD_SPEED, defer the mutation and fact too.
        assert pending_save is None
        pending_save = complete
        log('speed_before_save')
    else:
        complete()


def entry(role, content, **extra):
    with STATE_LOCK:
        # Pi 1.10 persists the initial patch before the first user turn. It
        # belongs to get_entries and the file, not the stream of visible blocks.
        if CONTEXT and role == 'user' and not any(e['type'] == 'message' for e in ENTRIES):
            entry(**CONTEXT['system'])
        used = {item['id'] for item in ENTRIES}
        index = len(ENTRIES)
        while f'e{index}' in used:
            index += 1
        item = {'type': 'message', 'id': f'e{index}', 'parentId': ENTRIES[-1]['id'] if ENTRIES else None,
                'message': {'role': role, 'content': content, 'timestamp': index + 1, **extra}}
        persist(item)
        ENTRIES.append(item)
        return item


def initial_history():
    entry('user', [{'type': 'text', 'text': 'PRECOMPACTION_USER_MARKER'}])
    entry('assistant', [{'type': 'thinking', 'thinking': 'THINKING_VISIBLE_MARKER'},
                        {'type': 'text', 'text': 'PRECOMPACTION_ASSISTANT_MARKER'},
                        {'type': 'toolCall', 'id': 'tool-one', 'name': 'read', 'arguments': {'path': 'fixture.txt'}},
                        {'type': 'toolCall', 'id': 'tool-two', 'name': 'bash', 'arguments': {'command': 'fixture only'}}], stopReason='toolUse')
    entry('toolResult', [{'type': 'text', 'text': 'Tool preview\nTOOL_DEEP_LINE\nCOPY_ME 中文\nLast tool line'}], toolCallId='tool-one', toolName='read')
    entry('toolResult', [{'type': 'text', 'text': 'SECOND_TOOL_OUTPUT'}], toolCallId='tool-two', toolName='bash')
    compact = {'type': 'compaction', 'id': 'compact', 'parentId': ENTRIES[-1]['id'], 'summary': 'COMPACTION_BOUNDARY\n' + 'HIDDEN_COMPACTION_BODY\n' * 150, 'firstKeptEntryId': 'e1', 'tokensBefore': 1000}
    persist(compact)
    ENTRIES.append(compact)
    entry('assistant', [{'type': 'text', 'text': '```text\n' + '\n'.join(f'SCROLL_LINE_{i}' for i in range(40)) + '\n```\n\nPOSTCOMPACTION_MARKER'}], stopReason='stop')


if SESSION_FILE.exists() and SESSION_FILE.stat().st_size > 0:
    records = [json.loads(line) for line in SESSION_FILE.read_text().splitlines() if line.strip()]
    header, *ENTRIES = records
    SESSION_ID = header['id']
else:
    SESSION_FILE.parent.mkdir(parents=True, exist_ok=True)
    persist({'type': 'session', 'version': 3, 'id': SESSION_ID, 'cwd': os.getcwd(),
             'timestamp': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())})
    if not CONTEXT:
        initial_history()


def record_setting(kind, **fields):
    if os.getenv('MOGU_TEST_PI_SETTINGS') != '1':
        return
    row = dict(type=kind, id=f'setting-{len(ENTRIES)}',
               parentId=ENTRIES[-1]['id'] if ENTRIES else None, **fields)
    persist(row)
    ENTRIES.append(row)


if not ENTRIES:
    record_setting('model_change', provider=MODEL['provider'], modelId=MODEL['id'])
    record_setting('thinking_level_change', thinkingLevel=THINKING)


# A selected native branch need not end at the last physical record.
DRAFT_LEAF = os.getenv('MOGU_TEST_DRAFT_LEAF')
if DRAFT_LEAF and not ENTRIES:
    setting = dict(type='model_change', id='settings', parentId=None, provider=PROVIDER, modelId='fixture-model')
    user = dict(type='message', id='user', parentId=None, message=dict(role='user', content='selected user'))
    ENTRIES.extend([user, setting] if DRAFT_LEAF == 'user' else [setting, user])
    for row in ENTRIES:
        if not (row is user and DRAFT_LEAF == 'unsaved'):
            persist(row)


# Only the explicit held-turn fixture uses this native queue. The test can
# release it after approval without relying on timers or simulated WS patches.
held_turn = False
native_steering = []
native_followup = []
queue_approved = threading.Event()
pending_clear = None
stream_release = threading.Event() if os.getenv('MOGU_TEST_PI_ACK') == 'gated' else None


def controls():
    global BUSY, held_turn, pending_prompt, pending_save, pending_speed, NAME
    path = ROOT / f'control-{PID}.jsonl'
    path.touch()
    with path.open() as source:
        while not STOP.is_set():
            line = source.readline()
            if not line:
                STOP.wait(.02)
                continue
            action = json.loads(line)
            if action.get('type') == 'fixture_exit':
                if action.get('mode') == 'last-write':
                    entry('user', [{'type': 'text', 'text': 'late user entry'}])
                os._exit(7)
            if action.get('type') == 'fixture_oversized_frame':
                item = entry('assistant', [{'type': 'text', 'text': 'recovered'}], stopReason='stop')
                # Pad a valid event past Pi's 272 MiB frame limit without
                # inflating the persisted entry, wire journal or Python heap.
                event = json.dumps({'type': 'message_end', 'message': item['message']})
                with LOCK:
                    out = sys.__stdout__.buffer
                    out.write(event.encode())
                    padding = b' ' * (1 << 20)
                    for _ in range(272):
                        out.write(padding)
                    out.write(b'\n')
                    out.flush()
                continue
            if action.get('type') == 'fixture_invalid_frame':
                with LOCK:
                    # Bypass handoff_pi's JSON-aware stdout wrapper for this line only.
                    print(r'{"type":"extension_ui_request","id":"bad","method":"confirm","title":"demo-token\ invalid"}',
                          file=sys.__stdout__, flush=True)
                continue
            if stream_release is not None and action.get('type') == 'fixture_release_stream':
                stream_release.set()
                continue
            if RPC_OVERRIDES and action.get('type') == 'fixture_release_stats':
                number = action['number']
                reply_stats(number, held_stats.pop(number))
                continue
            if action.get('type') == 'fixture_commit_speed':
                commit, pending_save = pending_save, None
                commit()
                continue
            if action.get('type') == 'fixture_finish_speed':
                assert pending_speed
                emit(pending_speed)
                pending_speed = None
                continue
            if action.get('type') == 'fixture_consume_steer':
                assert held_turn and native_steering
                native_steering.pop(0)
                emit({'type': 'queue_update', 'steering': list(native_steering), 'followUp': list(native_followup)})
                continue
            if action.get('type') == 'fixture_clear_response':
                assert pending_clear
                emit(pending_clear)
                continue
            if action.get('type') == 'fixture_prompt_response':
                assert pending_prompt
                action.update(type='response', command='prompt', id=pending_prompt)
                pending_prompt = None
            if action.get('type') == 'fixture_drain_followup':
                assert held_turn and native_followup and queue_approved.wait(timeout=5)
                text = native_followup.pop(0)
                emit({'type': 'queue_update', 'steering': [], 'followUp': list(native_followup)})
                for role, body in [('user', text), ('assistant', 'late native followup answer')]:
                    item = entry(role, [{'type': 'text', 'text': body}], **({'stopReason': 'stop'} if role == 'assistant' else {}))
                    emit({'type': 'message_end', 'message': item['message']})
                BUSY = held_turn = False
                emit({'type': 'agent_settled'})
                continue
            if action.get('type') == 'fixture_marker':
                NAME = action['name']
                emit({'type': 'session_info_changed', 'name': NAME})
                continue
            if action.get('type') == 'agent_start':
                BUSY = True
            elif action.get('type') == 'agent_settled':
                BUSY = held_turn = False
            elif action.get('type') == 'message_end':
                message = dict(action['message'])
                if message['role'] == 'assistant':
                    message.setdefault('stopReason', 'stop')
                action['message'] = message
                item = entry(message['role'], message['content'], **{key: value for key, value in message.items() if key not in ('role', 'content')})
                if os.getenv('MOGU_TEST_NATIVE_EVENTS') == '1':
                    action['message'] = item['message']
            emit(action)


NAME = next((item['name'] for item in reversed(ENTRIES) if item['type'] == 'session_info'), '')
SLOW = threading.Event()
stream_cancel = None


def slow_turn(cancel, gate):
    global BUSY
    # Normal slow turns finish after 40 deltas. Layout probes stop via Abort
    # or release their own gate after observing a real streaming update.
    deadline = time.monotonic() + 45
    i = 0
    while BUSY and (cancel is not None or i < 40):
        # The first delta identifies this turn even after a prior abort.
        delta = f'slow0 ({gate.name}) ' if gate and not i else f'slow{i} '
        emit({'type': 'message_update', 'assistantMessageEvent': {
            'type': 'text_delta', 'contentIndex': 0, 'delta': delta}})
        i += 1
        if (cancel or STOP).wait(.1) or STOP.is_set():
            break
        if gate and (time.monotonic() >= deadline or not gate.exists()):
            break
    if not BUSY or STOP.is_set() or (cancel and cancel.is_set()):
        SLOW.clear()
        return
    if gate and time.monotonic() >= deadline:
        error = 'Gated slow turn timed out'
        reply = entry('assistant', [{'type': 'text', 'text': error}], stopReason='error', errorMessage=error)
    else:
        reply = entry('assistant', [{'type': 'text', 'text': 'SLOW_DONE'}], stopReason='stop')
    emit({'type': 'message_end', 'message': reply['message']})
    BUSY = False
    emit({'type': 'agent_settled'})
    SLOW.clear()


def worker_task(index, title, status, preset, usage, activities, result=None, finished=None, transcript=None):
    # Field names follow pi-goui toolrender/cards/worker.go WorkerCardFrom and
    # cards/worker_test.go workerFixture (kind=worker-ui details).
    task = {'index': index, 'mode': 'implement', 'title': title, 'objective': title + ' objective',
            'status': status, 'requestedPreset': preset, 'modelId': 'test/fixture-worker', 'thinking': 'high', 'sessionMode': 'fork',
            'startedAt': 1000 + index, 'usage': usage, 'activities': activities}
    if finished is not None:
        task['finishedAt'] = finished
    if result is not None:
        task['result'] = result
    if transcript is not None:
        task['transcript'] = {'version': 1, 'id': transcript}
    return task


# Worker task recordings served through the bridge (worker.transcript, as the
# pi-ui extension does). The ids are opaque; nothing is read from disk.
# /mogu-worker: T_LIVE grows with the batch (WORKER_STAGE), T_DONE is complete.
# /mogu-worker-broken: T_MISSING (transcript-not-found), T_INCOMPLETE (ends
# without a complete terminal record), a task without a recording, T_INVALID
# (invalid-transcript) and T_SLOW (reply gated by hold-transcript).
T_LIVE = '00000000-0000-4000-8000-000000000001'
T_DONE = '00000000-0000-4000-8000-000000000002'
T_MISSING = '00000000-0000-4000-8000-000000000003'
T_INCOMPLETE = '00000000-0000-4000-8000-000000000004'
T_INVALID = '00000000-0000-4000-8000-000000000005'
T_SLOW = '00000000-0000-4000-8000-000000000006'
WORKER_STAGE = 0
CURSORS = {}


def t_msg(role, content, ts, **extra):
    return {'role': role, 'content': content, 'timestamp': ts, **extra}


def t_header(tid):
    inherited = [
        {'type': 'message', 'id': 'w0', 'parentId': None,
         'message': t_msg('user', [{'type': 'text', 'text': 'INHERITED_PARENT_MARKER'}], 1)},
        {'type': 'message', 'id': 'w1', 'parentId': 'w0',
         'message': t_msg('assistant', [{'type': 'text', 'text': 'INHERITED_REPLY_MARKER'}], 2, stopReason='stop')}]
    return {'type': 'worker_transcript_header', 'version': 1, 'id': tid, 'cwd': os.getcwd(), 'entries': inherited}


def t_records(tid):
    # Records available now for tid, or None when the recording does not exist.
    head = [t_header(tid), {'type': 'agent_start'},
            {'type': 'message_end', 'message': t_msg('user', [{'type': 'text', 'text': 'WORKER_CHILD_PROMPT ' + tid[-1]}], 10)}]
    thinking = [{'type': 'message_update', 'assistantMessageEvent': {'type': 'thinking_delta', 'contentIndex': 0, 'delta': d}}
                for d in ('WORKER_CHILD_', 'THINKING')]
    call_args = {'path': 'cards.go'}
    call = [{'type': 'message_end', 'message': t_msg('assistant', [
                {'type': 'thinking', 'thinking': 'WORKER_CHILD_THINKING'},
                {'type': 'text', 'text': 'WORKER_CHILD_READING'},
                {'type': 'toolCall', 'id': 'child-read-1', 'name': 'read', 'arguments': call_args}], 11, stopReason='toolUse')},
            {'type': 'tool_execution_start', 'toolCallId': 'child-read-1', 'toolName': 'read', 'args': call_args}]
    result = [{'type': 'tool_execution_end', 'toolCallId': 'child-read-1', 'toolName': 'read',
               'result': {'content': [{'type': 'text', 'text': 'WORKER_CHILD_TOOL_OUTPUT'}]}, 'isError': False},
              {'type': 'message_end', 'message': t_msg('toolResult', [{'type': 'text', 'text': 'WORKER_CHILD_TOOL_OUTPUT'}], 12,
                                                        toolCallId='child-read-1', toolName='read', isError=False)}]
    final = [{'type': 'message_end', 'message': t_msg('assistant', [{'type': 'text', 'text': 'WORKER_CHILD_DONE ' + tid[-1]}], 13, stopReason='stop')},
             {'type': 'agent_end'}]
    if tid == T_LIVE:
        stages = [head, head + thinking + call, head + thinking + call + result,
                  head + thinking + call + result + final + [{'type': 'worker_transcript_end', 'status': 'completed', 'complete': True}]]
        return stages[min(WORKER_STAGE, 3)]
    if tid == T_DONE:
        return head + thinking + call + result + final + [{'type': 'worker_transcript_end', 'status': 'completed', 'complete': True}]
    if tid == T_INCOMPLETE:
        return head + thinking + call + [{'type': 'worker_transcript_end', 'status': 'failed', 'complete': False, 'error': 'WORKER_CHILD_CRASHED'}]
    if tid == T_SLOW:
        return head + final + [{'type': 'worker_transcript_end', 'status': 'completed', 'complete': True}]
    return None


def transcript_reply(params):
    descriptor = (params or {}).get('descriptor') or {}
    tid = descriptor.get('id')
    if descriptor.get('version') != 1 or tid == T_INVALID:
        return {'error': {'code': 'invalid-transcript', 'message': 'Invalid Worker transcript header'}}
    records = t_records(tid)
    if records is None:
        return {'error': {'code': 'transcript-not-found', 'message': 'Worker transcript is unavailable or expired'}}
    previous = CURSORS.get(params.get('cursor') or '')
    if previous and tid == T_LIVE and (ROOT / 'fail-worker-read').exists():
        return {'error': {'code': 'transcript-read-failed', 'message': 'temporary read failure'}}
    offset = previous[1] if previous and previous[0] == tid else 0
    token = str(uuid.uuid4())
    CURSORS[token] = (tid, len(records))
    return {'result': {'cursor': token, 'reset': offset == 0, 'records': records[offset:], 'more': False, 'partial': False}}


def worker_details(tasks, status, snapshot):
    done = sum(1 for t in tasks if t['status'] == 'completed')
    return {'kind': 'worker-ui', 'batchId': 'fixture-batch', 'status': status, 'snapshotAt': snapshot,
            'startedAt': 1000, 'total': len(tasks), 'completed': done, 'tasks': tasks}


def tool_turn(prompt, name, args, updates, final_text, final_details, pause=0.0, on_update=None, before_end=None):
    # One synthetic tool round trip: assistant tool call, execution events, a
    # persisted toolResult and a closing assistant reply.
    global BUSY
    call_id = f'{name}-fixture-{len(ENTRIES)}'
    user = entry('user', [{'type': 'text', 'text': prompt}])
    emit({'type': 'agent_start'})
    emit({'type': 'message_end', 'message': user['message']})
    call = entry('assistant', [{'type': 'toolCall', 'id': call_id, 'name': name, 'arguments': args}], stopReason='toolUse')
    emit({'type': 'message_end', 'message': call['message']})
    emit({'type': 'tool_execution_start', 'toolCallId': call_id, 'toolName': name, 'args': args})
    for i, partial in enumerate(updates):
        if on_update:
            on_update(i)
        emit({'type': 'tool_execution_update', 'toolCallId': call_id, 'toolName': name, 'args': args, 'partialResult': partial})
        time.sleep(.05)
    if pause:
        time.sleep(pause)
    if before_end:
        before_end()
    result = {'content': [{'type': 'text', 'text': final_text}]}
    if final_details is not None:
        result['details'] = final_details
    emit({'type': 'tool_execution_end', 'toolCallId': call_id, 'toolName': name, 'result': result, 'isError': False})
    extra = {'toolCallId': call_id, 'toolName': name, 'isError': False}
    if final_details is not None:
        extra['details'] = final_details
    tool_result = entry('toolResult', result['content'], **extra)
    emit({'type': 'message_end', 'message': tool_result['message']})
    reply = entry('assistant', [{'type': 'text', 'text': f'{name} fixture done'}], stopReason='stop')
    emit({'type': 'message_end', 'message': reply['message']})
    BUSY = False
    emit({'type': 'agent_settled'})


def worker_turn(prompt):
    global WORKER_STAGE
    args = {'tasks': [{'mode': 'implement', 'title': 'Port worker cards', 'objective': 'Port worker cards objective'},
                      {'mode': 'implement', 'title': 'Verify inspector', 'objective': 'Verify inspector objective'}]}
    reading = [{'id': 'read-1', 'type': 'tool', 'status': 'completed', 'label': 'read', 'detail': 'worker.go'}]
    first = [worker_task(0, 'Port worker cards', 'running', 'normal', {'input': 10, 'lastInput': 1200, 'output': 300, 'turns': 1}, reading, transcript=T_LIVE),
             worker_task(1, 'Verify inspector', 'queued', 'fast', {'input': 0, 'lastInput': 0, 'output': 0, 'turns': 0}, [], transcript=T_DONE)]
    second = [worker_task(0, 'Port worker cards', 'running', 'normal', {'input': 20, 'lastInput': 2400, 'output': 650, 'turns': 2},
                          reading + [{'id': 'edit-1', 'type': 'tool', 'status': 'running', 'label': 'edit', 'detail': 'cards.go'}], transcript=T_LIVE),
              worker_task(1, 'Verify inspector', 'queued', 'fast', {'input': 0, 'lastInput': 0, 'output': 0, 'turns': 0}, [], transcript=T_DONE)]
    done = [worker_task(0, 'Port worker cards', 'completed', 'normal', {'input': 30, 'lastInput': 3000, 'output': 900, 'turns': 3}, reading,
                        {'status': 'completed', 'summary': ['WORKER_TASK_ONE_DONE'], 'changed_files': [{'path': 'cards.go', 'kind': 'modified'}]}, 5000, transcript=T_LIVE),
            worker_task(1, 'Verify inspector', 'completed', 'fast', {'input': 15, 'lastInput': 800, 'output': 120, 'turns': 1}, [],
                        {'status': 'completed', 'summary': ['WORKER_TASK_TWO_DONE'],
                         'validation': [{'command': 'go test ./...', 'result': 'passed', 'details': 'fixture'}]}, 6000, transcript=T_DONE)]
    updates = [{'content': [{'type': 'text', 'text': 'running'}], 'details': worker_details(first, 'running', 2000)},
               {'content': [{'type': 'text', 'text': 'running'}], 'details': worker_details(second, 'running', 3000)}]

    def stage(n):
        global WORKER_STAGE
        WORKER_STAGE = n

    WORKER_STAGE = 1
    tool_turn(prompt, 'worker', args, updates, 'WORKER_BATCH_DONE', worker_details(done, 'completed', 6000), pause=1.5,
              on_update=lambda i: stage(2 if i else 1), before_end=lambda: stage(3))


def worker_broken_turn(prompt):
    # Finished tasks whose recordings cannot (fully) be read; see T_*.
    tasks = [worker_task(i, title, 'completed', 'normal', {'input': 1, 'output': 1, 'turns': 1}, [],
                         {'status': 'completed', 'summary': [title]}, 2000, transcript=tid)
             for i, (title, tid) in enumerate([('Missing recording', T_MISSING), ('Incomplete recording', T_INCOMPLETE),
                                               ('No recording', None), ('Invalid recording', T_INVALID), ('Slow recording', T_SLOW)])]
    tool_turn(prompt, 'worker', {'tasks': [{'mode': 'implement', 'title': t['title'], 'objective': t['objective']} for t in tasks]},
              [], 'WORKER_BROKEN_DONE', worker_details(tasks, 'completed', 2000))


def big_turn(prompt):
    text = '\n'.join(f'BIG_LINE_{n}' for n in range(1, 301))
    tool_turn(prompt, 'bash', {'command': 'fixture-big-output'}, [], text, None)


MOGU_DIALOGS = {
    '/mogu-select': {'type': 'extension_ui_request', 'id': 'mogu-fixture-select', 'method': 'select',
                      'title': 'Pick a fruit', 'options': ['apple', 'banana', 'cherry']},
    '/mogu-input': {'type': 'extension_ui_request', 'id': 'mogu-fixture-input', 'method': 'input',
                     'title': 'Your name?', 'placeholder': 'type here'},
    '/mogu-editor': {'type': 'extension_ui_request', 'id': 'mogu-fixture-editor', 'method': 'editor',
                      'title': 'Edit notes', 'prefill': 'line one'},
    '/mogu-timeout': {'type': 'extension_ui_request', 'id': 'mogu-fixture-timeout', 'method': 'confirm',
                       'title': 'Quick?', 'message': 'expires soon', 'timeout': 3000},
    '/mogu-questions': {'type': 'extension_ui_request', 'id': 'mogu-fixture-questions', 'method': 'input',
                         'title': 'pi-goui:ask-question:v1', 'placeholder': json.dumps({'review': False, 'questions': [
                             {'label': 'Color', 'question': 'Favourite colour?', 'options': ['red', 'blue']},
                             {'label': 'Pets', 'question': 'Which pets?', 'options': ['cat', 'dog'], 'multiSelect': True}]})},
}
pending_prompt = None
started_queue = []
started_lock = threading.Lock()

def run_started(message, images):
    global BUSY
    emit({'type': 'agent_start'})
    while True:
        user = entry('user', [{'type': 'text', 'text': message}] + images)
        emit({'type': 'message_end', 'message': user['message']})
        extra = context_turn()
        for delta in ('Fixture ', 'prompt ', 'completed'):
            emit({'type': 'message_update', 'assistantMessageEvent': {
                'type': 'text_delta', 'contentIndex': 0, 'delta': delta}})
            time.sleep(.15)
        assistant = entry('assistant', [{'type': 'text', 'text': 'Fixture prompt completed'}], stopReason='stop', **extra)
        emit({'type': 'message_end', 'message': assistant['message']})
        with started_lock:
            if not started_queue:
                emit({'type': 'agent_end', 'messages': []})
                BUSY = False
                emit({'type': 'agent_settled'})
                return
            message, images = started_queue.pop(0)


def context_turn():
    if not CONTEXT:
        return {}
    for message in CONTEXT['messages']:
        item = entry(**message)
        emit({'type': 'message_end', 'message': item['message']})
    return {'model': MODEL['id'], 'provider': MODEL['provider'], 'usage': CONTEXT['usage']}


def context_stats():
    window = CONTEXT['contextWindow']
    with STATE_LOCK:
        usages = [e['message']['usage'] for e in ENTRIES if 'usage' in e.get('message', {})]
    context = {'contextWindow': window}
    if usages:
        used = usages[-1]['totalTokens']
        context.update(tokens=used, percent=100 * used / window)
    totals = {k: sum(u[k] for u in usages) for k in CONTEXT['usage']}
    totals['total'] = totals.pop('totalTokens')
    return {'tokens': totals, 'contextUsage': context}


log('start', argv=sys.argv[1:], cwd=os.getcwd(), home=os.environ['HOME'])
threading.Thread(target=controls, daemon=True).start()
try:
    for line in sys.stdin:
        c = json.loads(line)
        log('command', command=c)
        typ = c['type']
        data = {}
        if typ == 'extension_ui_response':
            if c['id'] == 'queue-approval' and c.get('confirmed') is True:
                queue_approved.set()
            elif pending_prompt and c['id'] == 'fixture-dialog':
                emit({'type': 'response', 'command': 'prompt', 'id': pending_prompt,
                      'success': True, 'data': {'disposition': 'handled'}})
                pending_prompt = None
            elif pending_prompt and c['id'].startswith('mogu-fixture-'):
                # TUI fixtures: record the answer as an assistant message.
                answer = {k: v for k, v in c.items() if k not in ('type', 'id')}
                emit({'type': 'agent_start'})
                reply = entry('assistant', [{'type': 'text', 'text': 'ANSWER ' + json.dumps(answer, ensure_ascii=False)}], stopReason='stop')
                emit({'type': 'message_end', 'message': reply['message']})
                emit({'type': 'agent_settled'})
                emit({'type': 'response', 'command': 'prompt', 'id': pending_prompt,
                      'success': True, 'data': {'disposition': 'started'}})
                pending_prompt = None
            continue
        if typ == 'get_state':
            data = {'model': MODEL, 'thinkingLevel': THINKING, 'sessionId': SESSION_ID, 'sessionName': NAME, 'isStreaming': BUSY, 'isCompacting': False, 'pendingMessageCount': len(native_followup), 'sessionFile': str(SESSION_FILE)}
            if RPC_OVERRIDES:
                override_state(data)
        elif typ == 'get_entries':
            # Simulate a setter event reaching the actor after the setter
            # response, while the confirmation snapshot is still in flight.
            if thinking_events > 0:
                thinking_events -= 1
                emit({'type': 'thinking_level_changed', 'level': THINKING})
                time.sleep(.05)
            # Route tests: a non-UI event overtakes this snapshot query. The
            # file holds a remaining count, "always", or "run" (once: a run
            # starts before this answer); absent means none.
            noise = ROOT / 'entries-noise'
            if noise.exists():
                left = noise.read_text().strip()
                if left == 'run':
                    noise.write_text('0')
                    BUSY = True
                    emit({'type': 'agent_start'})
                    time.sleep(.05)
                elif left == 'always' or int(left or 0) > 0:
                    if left != 'always':
                        noise.write_text(str(int(left) - 1))
                    emit({'type': 'fixture_noise'})
                    time.sleep(.05)
            with STATE_LOCK:
                leaf = ENTRIES[-1]['id'] if ENTRIES else None
                if DRAFT_LEAF in ('user', 'settings'):
                    leaf = DRAFT_LEAF
                data = {'entries': list(ENTRIES)}
                if DRAFT_LEAF != 'missing':
                    data['leafId'] = leaf
        elif typ == 'get_session_stats':
            data = context_stats() if CONTEXT else {
                'tokens': {'input': 120, 'output': 80, 'total': 200}, 'cost': .125,
                'contextUsage': {'tokens': 200, 'percent': .1, 'contextWindow': 200000}}
        elif typ == 'get_commands':
            bridge = os.getenv('MOGU_TEST_BRIDGE') or (CODEX_TEST and settings(CODEX).get('mode') != 'absent')
            commands = [{'name': 'pi-ui-rpc', 'source': 'extension'}] if bridge else []
            data = {'commands': commands}
            if RPC_OVERRIDES:
                data = settings(RPC_OVERRIDES).get('commands', data)
        elif typ == 'get_available_models':
            data = {'models': MODELS}
        elif typ == 'get_available_thinking_levels':
            data = {'levels': model_levels(MODEL)}
        elif typ == 'set_thinking_level':
            # The first fixture model also accepts synthetic order markers
            # in the legacy pipelining test; they are not selectable levels.
            if MODEL['id'] == 'fixture-second' and c['level'] not in model_levels(MODEL):
                emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': False,
                      'error': 'unsupported thinking level'})
                continue
            THINKING = c['level']
            thinking_events = int(os.getenv('MOGU_TEST_THINKING_EVENTS', '0'))
            record_setting('thinking_level_change', thinkingLevel=THINKING)
            data = {'level': THINKING}
        elif typ == 'cycle_thinking_level':
            THINKING = 'high' if THINKING == 'medium' else 'medium'
            data = {'level': THINKING}
        elif typ == 'set_model':
            MODEL = next(model for model in MODELS if model['provider'] == c['provider'] and model['id'] == c['modelId'])
            record_setting('model_change', provider=MODEL['provider'], modelId=MODEL['id'])
            level = switch_thinking(MODEL)
            if level != THINKING:
                THINKING = level
                record_setting('thinking_level_change', thinkingLevel=THINKING)
            data = {'model': MODEL, 'thinkingLevel': THINKING}
        elif typ == 'cycle_model':
            MODEL = MODELS[1 if MODEL == MODELS[0] else 0]
            data = {'model': MODEL, 'thinkingLevel': THINKING}
        elif typ == 'set_session_name':
            NAME = c['name']
            item = {'type': 'session_info', 'name': NAME, 'id': f'n{len(ENTRIES)}',
                    'parentId': ENTRIES[-1]['id'] if ENTRIES else None}
            persist(item)
            ENTRIES.append(item)
            emit({'type': 'session_info_changed', 'name': NAME})
        elif typ == 'compact':
            emit({'type': 'compaction_end'})
        elif typ == 'prompt' and c['message'].startswith('/pi-ui-rpc '):
            request = json.loads(c['message'].partition(' ')[2])
            mode = os.getenv('MOGU_TEST_BRIDGE')
            if CODEX_TEST and request.get('method', '').startswith('codex-fast.'):
                codex_request(c, request)
                continue
            if mode == 'unavailable':
                reply = {'error': {'code': 'unavailable', 'message': 'no activity certificate'}}
            elif FAST_TEST and os.getenv('MOGU_TEST_BAD_SPEED') == '1' and request.get('method') == 'codex-fast.apply':
                log('speed_refused', level=request['params']['level'])
                reply = {'result': {'level': 'fast', 'levels': ['normal', 'fast']}}
            elif FAST_TEST and request.get('method') in ('codex-fast.get', 'codex-fast.apply', 'codex-fast.set'):
                reply = speed_reply(request, {})
            elif request.get('method') == 'worker.transcript':
                reply = transcript_reply(request.get('params'))
                if (request.get('params') or {}).get('descriptor', {}).get('id') == T_SLOW:
                    # Keep the RPC loop responsive while the test gates a late reply.
                    def late(message=json.dumps(dict(id=request['id'], **reply))):
                        while (ROOT / 'hold-transcript').exists():
                            time.sleep(0.01)
                        emit({'type': 'extension_ui_request', 'method': 'notify', 'message': 'pi-ui:rpc:v1:' + message})
                    threading.Thread(target=late, daemon=True).start()
                    emit({'type': 'response', 'id': c.get('id'), 'command': typ, 'success': True, 'data': {'disposition': 'handled'}})
                    continue
            elif mode == 'worker' and request.get('method') != 'session.activity':
                # Like the real bridge: unregistered methods are unavailable.
                reply = {'error': {'code': 'unavailable', 'message': 'Extension method unavailable: ' + str(request.get('method'))}}
            elif mode == 'worker':
                # A bridge that certifies the fixture's real activity.
                busy = BUSY
                if (ROOT / 'hold-controller-idle').exists():
                    busy = True
                    (ROOT / 'controller-idle-probed').touch()
                if ABORT_BARRIER and abort_settled.is_set():
                    busy = not (ROOT / 'allow-abort-idle').exists()
                    (ROOT / 'abort-idle-probed').touch()
                reply = {'result': {'version': 1, 'idle': not busy, 'reasons': ['fixture run'] if busy else []}}
            elif mode == 'malformed':
                reply = {'result': {'version': 1, 'idle': True}}
            else:
                reply = {'result': {'version': 1, 'idle': mode != 'busy',
                                    'reasons': ['pending fixture'] if mode == 'busy' else []}}
            response = rpc_response(request, reply)
            if request.get('method') == 'codex-fast.set' and os.getenv('MOGU_TEST_HOLD_SPEED') == '1':
                pending_speed = response
                log('speed_pending')
            else:
                emit(response)
            data = {'disposition': 'handled'}
        elif typ == 'prompt' and c['message'] == '/crash-fixture':
            os._exit(7)
        elif typ == 'prompt' and c['message'] in MOGU_DIALOGS:
            # Additional TUI fixtures; each waits for one extension_ui_response.
            pending_prompt = c['id']
            emit(dict(MOGU_DIALOGS[c['message']]))
            continue
        elif typ == 'prompt' and c['message'] == '/mogu-plan':
            # The held running card can only be shown once the prompt
            # has a receipt. Keep the tool result gated on the browser.
            emit({'type': 'response', 'id': c['id'], 'command': typ, 'success': True,
                  'data': {'disposition': 'started'}})
            # Ordinary tool history for the Web fixture. Display extensions
            # arrive separately, not from the tool result.
            plan = [{'id': 'p1', 'goal': 'Read the fixture files', 'status': 'completed'},
                    {'id': 'p2', 'goal': 'Port the sidebar renderer and keep every geometry rule identical to the original implementation', 'status': 'in_progress'},
                    {'id': 'p3', 'goal': 'Verify with screenshots', 'status': 'pending'}]
            user = entry('user', [{'type': 'text', 'text': c['message']}])
            emit({'type': 'agent_start'})
            emit({'type': 'message_end', 'message': user['message']})
            call = entry('assistant', [{'type': 'toolCall', 'id': 'plan-1', 'name': 'update_plan', 'arguments': {'plan': plan}}], stopReason='toolUse')
            emit({'type': 'message_end', 'message': call['message']})
            # Only the Summary browser test gates this result on the live card.
            deadline = time.monotonic() + 8
            while (ROOT / 'hold-plan-result').exists():
                if time.monotonic() >= deadline:
                    raise TimeoutError('browser did not release the plan result')
                time.sleep(.01)
            result = entry('toolResult', [{'type': 'text', 'text': 'Plan updated'}], toolCallId='plan-1', toolName='update_plan', details={'plan': plan})
            emit({'type': 'tool_execution_end', 'toolCallId': 'plan-1', 'toolName': 'update_plan', 'result': {'content': [{'type': 'text', 'text': 'Plan updated'}], 'details': {'plan': plan}}})
            emit({'type': 'message_end', 'message': result['message']})
            done = entry('assistant', [{'type': 'text', 'text': 'Plan ready'}], stopReason='stop')
            emit({'type': 'message_end', 'message': done['message']})
            emit({'type': 'agent_settled'})
            continue  # already acknowledged
        elif typ == 'prompt' and c['message'] == '/mogu-fork':
            # Writes a child session file (parentSession -> this one) so the
            # sidebar shows a threaded RECENTS row; this session is unchanged.
            # The authenticated locator is the cold display fallback. Do not
            # rely on discovery parsing the child's first message for a title.
            child = SESSION_FILE.with_name(SESSION_FILE.stem + '-FORKED_CHILD.jsonl')
            with STATE_LOCK:
                first = next(i for i, e in enumerate(ENTRIES) if e.get('message', {}).get('role') == 'user')
                end = next((i for i in range(first + 1, len(ENTRIES))
                            if ENTRIES[i].get('message', {}).get('role') == 'user'), len(ENTRIES))
                prefix = ENTRIES[:end]
            with child.open('w', encoding='utf-8') as target:
                target.write(json.dumps({'type': 'session', 'version': 3, 'id': SESSION_ID + '-child', 'cwd': os.getcwd(),
                                         'parentSession': str(SESSION_FILE),
                                         'piGouiFork': {'version': 1, 'sourceId': SESSION_ID, 'turn': 1,
                                                        'userEntryId': prefix[first]['id'], 'cutoffEntryId': prefix[-1]['id']},
                                         'timestamp': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())}) + '\n')
                for e in prefix:
                    target.write(json.dumps(e) + '\n')
                target.write(json.dumps({'type': 'message', 'id': 'c0', 'parentId': prefix[-1]['id'],
                                         'message': {'role': 'user', 'content': [{'type': 'text', 'text': 'Child conversation'}], 'timestamp': 1}}) + '\n')
                target.write(json.dumps({'type': 'session_info', 'id': 'c1', 'parentId': 'c0',
                                         'name': 'FORKED_CHILD'}) + '\n')
            data = {'disposition': 'handled'}
        elif typ == 'prompt' and c['message'] == '/mogu-ui':
            # Status, widget, plan-free UI updates and a notify, then a normal reply.
            emit({'type': 'extension_ui_request', 'id': 'mogu-status', 'method': 'setStatus', 'statusKey': 'fixture', 'statusText': 'FIXTURE_STATUS'})
            emit({'type': 'extension_ui_request', 'id': 'mogu-widget', 'method': 'setWidget', 'widgetKey': 'fixture', 'widgetLines': ['FIXTURE_WIDGET_LINE']})
            emit({'type': 'extension_ui_request', 'id': 'mogu-notify', 'method': 'notify', 'message': 'FIXTURE_NOTICE', 'notifyType': 'warning'})
            data = {'disposition': 'handled'}
        elif typ == 'prompt' and c['message'] == '/reject-steer':
            emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': False, 'error': 'fixture rejected'})
            continue
        elif typ == 'prompt' and c['message'] == '/controller-before-ack':
            pending_prompt = c['id']
            emit({'type': 'agent_start'})
            emit({'type': 'message_update', 'assistantMessageEvent': {'type': 'text_delta', 'delta': 'draft'}})
            emit({'type': 'session_info_changed', 'name': 'draft sent'})
            continue
        elif typ == 'prompt' and c['message'] == '/controller-late-start':
            # The test releases agent_start and agent_settled after observing the ACK.
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] in ('/fixture-hold', '/controller-hold'):
            BUSY = held_turn = True
            queue_approved.clear()
            user = entry('user', [{'type': 'text', 'text': c['message']}])
            emit({'type': 'agent_start'})
            if c['message'] != '/controller-hold' or os.getenv('MOGU_TEST_SILENT_CONTROLLER_HOLD') != '1':
                emit({'type': 'message_end', 'message': user['message']})
            data = {'disposition': 'started'}
        elif typ == 'prompt' and held_turn and c.get('streamingBehavior') == 'followUp' and c['message'] == '/fixture-overlap':
            # Pi has settled the old run between the caller's final state
            # read and native dispatch. The new input starts its own run.
            emit({'type': 'agent_settled'})
            emit({'type': 'agent_start'})
            user = entry('user', [{'type': 'text', 'text': c['message']}])
            emit({'type': 'message_end', 'message': user['message']})
            pending_prompt = c['id']
            NAME = 'second run started'
            emit({'type': 'session_info_changed', 'name': NAME})
            continue
        elif typ == 'prompt' and held_turn and c.get('streamingBehavior') in ('steer', 'followUp'):
            queue = native_followup if c['streamingBehavior'] == 'followUp' else native_steering
            queue.append(c['message'])
            emit({'type': 'queue_update', 'steering': list(native_steering), 'followUp': list(native_followup)})
            if queue is native_followup:
                emit({'type': 'extension_ui_request', 'id': 'queue-approval', 'method': 'confirm', 'title': 'Continue native followup?'})
            data = {'disposition': 'queued'}
        elif typ == 'prompt' and (c['message'] in ('/mogu-slow', '/mogu-stream-until-abort') or
                                  c['message'].partition(' ')[0] == '/mogu-gated-slow'):
            # A long streaming turn in a thread, to exercise busy state and abort.
            gate = None
            if c['message'].startswith('/mogu-gated-slow'):
                match = re.fullmatch(r'/mogu-gated-slow ([0-9a-f]{32})', c['message'])
                gate = ROOT / ('hold-slow-' + match[1]) if match else None
                if BUSY or not gate or gate.is_symlink() or not gate.is_file():
                    emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': False, 'error': 'Busy or invalid slow gate'})
                    continue
            BUSY = True
            SLOW.set()
            user = entry('user', [{'type': 'text', 'text': c['message']}])
            emit({'type': 'agent_start'})
            emit({'type': 'message_end', 'message': user['message']})
            stream_cancel = threading.Event() if gate or c['message'] == '/mogu-stream-until-abort' else None
            stream = threading.Thread(target=slow_turn, args=(stream_cancel, gate), daemon=True)
            stream.start()
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] == '/mogu-worker':
            # A Worker batch (two kind=worker-ui updates, ~1.5 s running, final
            # snapshot), then a normal reply. It runs in a thread like a real
            # Pi, so bridge calls (worker.transcript) are answered meanwhile.
            BUSY = True
            threading.Thread(target=worker_turn, args=(c['message'],), daemon=True).start()
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] in ('/mogu-worker-broken', '/mogu-big'):
            # Finished Worker tasks with unreadable recordings, or a 300-line
            # bash result; then a normal reply.
            BUSY = True
            (worker_broken_turn if c['message'] == '/mogu-worker-broken' else big_turn)(c['message'])
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] == '/mogu-incomplete':
            # A turn whose reply stops at a tool call with no result (as after
            # a crash), so it cannot be forked; the run itself settles.
            BUSY = True
            user = entry('user', [{'type': 'text', 'text': c['message']}])
            emit({'type': 'agent_start'})
            emit({'type': 'message_end', 'message': user['message']})
            call = entry('assistant', [{'type': 'toolCall', 'id': 'dangling-1', 'name': 'bash', 'arguments': {'command': 'fixture only'}}], stopReason='toolUse')
            emit({'type': 'message_end', 'message': call['message']})
            BUSY = False
            emit({'type': 'agent_settled'})
            data = {'disposition': 'started'}
        elif typ == 'prompt' and SLOW.is_set() and c.get('streamingBehavior'):
            # Queued while the slow fixture runs; only acknowledged.
            data = {'disposition': 'queued'}
        elif typ == 'prompt' and c['message'] == '/ask':
            pending_prompt = c['id']
            emit({'type': 'extension_ui_request', 'id': 'fixture-dialog', 'method': 'confirm', 'title': 'Continue?'})
            continue
        elif typ == 'prompt' and (c['message'] == '/fixture-handled' or
                                  os.environ.get('MOGU_TEST_HANDLED_TRANSFER') == '1' and c['message'].endswith('/fixture-handled')):
            data = {'disposition': 'handled'}
        elif typ == 'prompt' and os.getenv('MOGU_TEST_PI_ACK') == 'started':
            with started_lock:
                args = (c['message'], c.get('images', []))
                if BUSY:
                    if c.get('streamingBehavior') not in ('steer', 'followUp'):
                        raise ValueError('busy prompt requires explicit behavior')
                    started_queue.append(args)
                    data = {'disposition': 'queued'}
                else:
                    BUSY = True
                    emit({'type': 'response', 'id': c.get('id'), 'command': typ, 'success': True, 'data': {'disposition': 'started'}})
                    threading.Thread(target=run_started, args=args, daemon=True).start()
                    continue
        elif typ == 'prompt':
            # Persist and publish a complete synthetic turn; never execute text.
            speed = {'fast': FAST_LEVEL} if FAST_TEST else {}
            log('settings_at_prompt', provider=MODEL['provider'], model=MODEL['id'], thinking=THINKING, **speed)
            BUSY = True
            if stream_release is not None:
                # Only stream after the submitter has observed acceptance over the wire.
                stream_release.clear()
                emit({'type': 'response', 'id': c['id'], 'command': typ, 'success': True, 'data': {'disposition': 'started'}})
                stream_release.wait()
            content = [{'type': 'text', 'text': c['message']}] + c.get('images', [])
            user = entry('user', content)
            emit({'type': 'agent_start'})
            emit({'type': 'message_end', 'message': user['message']})
            extra = context_turn()
            for delta in ('Fixture ', 'prompt ', 'completed'):
                emit({'type': 'message_update', 'assistantMessageEvent': {
                    'type': 'text_delta', 'contentIndex': 0, 'delta': delta}})
                time.sleep(.03)
            assistant = entry('assistant', [{'type': 'text', 'text': 'Fixture prompt completed'}], stopReason='stop', **extra)
            emit({'type': 'message_end', 'message': assistant['message']})
            BUSY = False
            emit({'type': 'agent_settled'})
            if stream_release is not None:
                continue  # already acknowledged
            data = {'disposition': 'started'}
        elif typ == 'abort' and (ROOT / 'reject-abort').exists():
            emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': False, 'error': 'fixture rejected'})
            continue
        elif typ == 'abort':
            if stream_cancel is not None:
                stream_cancel.set()
                stream.join()  # No late deltas after settlement or in the next turn.
                stream_cancel = None
                if not BUSY:  # A release won the race with Abort.
                    emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': True, 'data': {}})
                    continue
            BUSY = held_turn = False
            if ABORT_BARRIER:
                abort_settled.set()
            emit({'type': 'agent_settled', 'aborted': True})
            if ABORT_BARRIER:
                # Keep serving activity requests while withholding ACK.
                def abort_ack(request=c['id']):
                    while not (ROOT / 'allow-abort-ack').exists():
                        if STOP.wait(.01):
                            return
                    emit({'type': 'response', 'command': 'abort', 'id': request, 'success': True})
                threading.Thread(target=abort_ack, daemon=True).start()
                continue
        elif typ == 'clear_queue':
            mode = os.getenv('MOGU_TEST_CLEAR')
            if mode == 'reject' or (mode == 'delay' and pending_clear):
                emit({'type': 'response', 'id': c['id'], 'command': typ, 'success': False, 'error': 'clear rejected'})
                continue
            data = {'steering': list(native_steering), 'followUp': list(native_followup)}
            native_steering.clear()
            native_followup.clear()
            if mode == 'delay':
                pending_clear = {'type': 'response', 'id': c['id'], 'command': typ, 'success': True, 'data': data}
            emit({'type': 'queue_update', 'steering': [], 'followUp': []})
            if mode == 'delay':
                continue
            if mode == 'partial' or (ROOT / 'clear-partial').exists():
                del data['followUp']
        else:
            emit({'type': 'response', 'id': c.get('id'), 'command': typ, 'success': False, 'error': 'Unsupported fake command: ' + typ})
            continue
        response = {'type': 'response', 'id': c.get('id'), 'command': typ, 'success': True, 'data': data}
        if RPC_OVERRIDES and typ == 'get_session_stats':
            stats_calls += 1
            cfg = settings(RPC_OVERRIDES)
            if cfg.get('stats_step'):
                data['contextUsage']['tokens'] = 10000 * stats_calls
            if holds := cfg.get('stats_hold'):
                if stats_calls in holds:
                    held_stats[stats_calls] = response
                    stats_status('stats-held', stats_calls)
                else:
                    reply_stats(stats_calls, response)
                continue
        emit(response)
finally:
    STOP.set()
    if stream_cancel is not None:
        stream_cancel.set()
        stream.join()
    log('exit')
