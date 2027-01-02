#!/usr/bin/env python3
"""Deterministic pi JSONL fixture. No imports/calls to pi, models or tools."""
import fcntl
import json
import os
import pathlib
import re
import sys
import threading
import time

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
abort_acked = threading.Event()
THINKING = 'medium'
PROVIDER = 'test'
thinking_events = 0
BUSY = False
STEERING_QUEUE = []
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
        fcntl.flock(fd, fcntl.LOCK_EX)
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
    if cfg.get('state_status'):
        stats_status('state-reply', stats_calls)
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
    return not cfg.get('drop_state')


def stats_status(key, number):
    emit({'type': 'extension_ui_request', 'method': 'setStatus', 'statusKey': key, 'statusText': str(number)})


def reply_stats(number, response):
    # The next query can arrive as soon as the control thread flushes this reply.
    with STATS_REPLY_LOCK:
        emit(response)
        stats_status('stats-reply', number)


def entry(role, content, **extra):
    with STATE_LOCK:
        # Pi 1.10 persists the initial patch before the first user turn. It
        # belongs to get_entries and the file, not the stream of visible blocks.
        if role == 'user' and not any(e['type'] == 'message' for e in ENTRIES):
            if CONTEXT:
                entry(**CONTEXT['system'])
            elif (system := os.getenv('MOGU_TEST_PI_SYSTEM')) in ('1', 'unverified'):
                # Nonempty system content is not a settings patch: the turn
                # completes but cannot prove FirstUserAt.
                body = 'unexpected content' if system == 'unverified' else ''
                entry('system', body, sections={'identity': 'Fixture agent'})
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


if '--no-session' in sys.argv:
    assert '--session' not in sys.argv
elif SESSION_FILE.exists() and SESSION_FILE.stat().st_size > 0:
    records = [json.loads(line) for line in SESSION_FILE.read_text().splitlines() if line.strip()]
    header, *ENTRIES = records
    SESSION_ID = header['id']
else:
    # The runner owns ROOT and Pi reserves the --session path. A writer
    # still starting on cancellation must never recreate a deleted sandbox.
    if os.getenv('MOGU_TEST_EMPTY_SESSION') == '1':
        import uuid
        SESSION_ID = str(uuid.uuid4())
    persist({'type': 'session', 'version': 3, 'id': SESSION_ID, 'cwd': os.getcwd(),
             'timestamp': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())})
    if not CONTEXT and os.getenv('MOGU_TEST_EMPTY_SESSION') != '1':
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


stream_release = threading.Event() if os.getenv('MOGU_TEST_PI_ACK') == 'gated' else None


CONTROL_PATH = ROOT / f'control-{PID}.jsonl'


def controls():
    global BUSY, pending_prompt, NAME
    buf = ''
    with CONTROL_PATH.open() as source:
        while not STOP.is_set():
            chunk = source.readline()
            if not chunk:
                STOP.wait(.005)
                continue
            buf += chunk
            if not buf.endswith('\n'):
                STOP.wait(.005)
                continue
            line, buf = buf, ''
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
                    print(r'{"type":"extension_ui_request","id":"bad","method":"confirm","title":"demo-token\ invalid"}',
                          flush=True)
                continue
            if stream_release is not None and action.get('type') == 'fixture_release_stream':
                stream_release.set()
                continue
            if RPC_OVERRIDES and action.get('type') == 'fixture_release_stats':
                number = action['number']
                reply_stats(number, held_stats.pop(number))
                continue
            if action.get('type') == 'fixture_prompt_response':
                assert pending_prompt
                action.update(type='response', command='prompt', id=pending_prompt)
                pending_prompt = None
                if not action['success']:
                    BUSY = False
            if action.get('type') == 'fixture_marker':
                NAME = action['name']
                emit({'type': 'session_info_changed', 'name': NAME})
                continue
            if action.get('type') == 'agent_start':
                BUSY = True
            elif action.get('type') == 'agent_settled':
                BUSY = False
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
        return
    if gate and time.monotonic() >= deadline:
        error = 'Gated slow turn timed out'
        reply = entry('assistant', [{'type': 'text', 'text': error}], stopReason='error', errorMessage=error)
    else:
        reply = entry('assistant', [{'type': 'text', 'text': 'SLOW_DONE'}], stopReason='stop')
    emit({'type': 'message_end', 'message': reply['message']})
    BUSY = False
    emit({'type': 'agent_settled'})


def worker_task(index, title, status, preset, usage, activities, result=None, finished=None, transcript=None):
    # Each task is part of the worker-ui snapshot in the tool result details.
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


# Opaque references in tool results are not a way to read recordings.
T_LIVE = '00000000-0000-4000-8000-000000000001'
T_DONE = '00000000-0000-4000-8000-000000000002'


def worker_details(tasks, status, snapshot):
    done = sum(1 for t in tasks if t['status'] == 'completed')
    return {'kind': 'worker-ui', 'batchId': 'fixture-batch', 'status': status, 'snapshotAt': snapshot,
            'startedAt': 1000, 'total': len(tasks), 'completed': done, 'tasks': tasks}


def tool_turn(prompt, name, args, updates, final_text, final_details):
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
    for partial in updates:
        emit({'type': 'tool_execution_update', 'toolCallId': call_id, 'toolName': name, 'args': args, 'partialResult': partial})
        time.sleep(.05)
    if name == 'worker':
        # Keep the running report available until its reader has opened it.
        # Completed-only tests do not need to wait for a simulated task.
        deadline = time.monotonic() + 15
        while (ROOT / 'hold-worker-result').exists():
            if time.monotonic() >= deadline:
                raise TimeoutError('worker report gate was not released')
            time.sleep(.01)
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
    tool_turn(prompt, 'worker', args, updates, 'WORKER_BATCH_DONE', worker_details(done, 'completed', 6000))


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
}
pending_prompt = None
started_thread = None


def stop_started():
    global started_thread
    if started_thread is not None:
        started_cancel.set()
        started_thread.join()
        started_thread = None


def resized_user(command):
    import base64
    import zlib

    # The browser sends a solid black canvas. Encode its resized grayscale PNG
    # without an image library; the native projection supplies the image marker.
    def chunk(kind, payload):
        return len(payload).to_bytes(4, 'big') + kind + payload + zlib.crc32(kind + payload).to_bytes(4, 'big')

    header = (2000).to_bytes(4, 'big') + (1510).to_bytes(4, 'big') + bytes([8, 0, 0, 0, 0])
    # Keep even this solid image larger than the initial history page so the
    # browser has to hydrate the native item before retiring its echo.
    encoder = zlib.compressobj(strategy=zlib.Z_HUFFMAN_ONLY)
    pixels = encoder.compress(bytes(2001 * 1510)) + encoder.flush()
    png = (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', header) +
           chunk(b'IDAT', pixels) + chunk(b'IEND', b''))
    image, = command['images']
    note = ('\n\n[Image: original 2448x1848, displayed at 2000x1510. '
            'Multiply coordinates by 1.22 to map to original image.]')
    return entry('user', [{'type': 'text', 'text': command['message'] + note},
                          dict(image, data=base64.b64encode(png).decode('ascii'))])


def run_started(message, images, cancel):
    global BUSY
    emit({'type': 'agent_start'})
    if cancel.is_set():
        return
    user = entry('user', [{'type': 'text', 'text': message}] + images)
    emit({'type': 'message_end', 'message': user['message']})
    extra = context_turn()
    for delta in ('Fixture ', 'prompt ', 'completed'):
        emit({'type': 'message_update', 'assistantMessageEvent': {
            'type': 'text_delta', 'contentIndex': 0, 'delta': delta}})
        if cancel.wait(.15):
            return
    assistant = entry('assistant', [{'type': 'text', 'text': 'Fixture prompt completed'}], stopReason='stop', **extra)
    emit({'type': 'message_end', 'message': assistant['message']})
    emit({'type': 'agent_end', 'messages': []})
    BUSY = False
    emit({'type': 'agent_settled'})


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


split_start = None
cleared = []
CONTROL_PATH.touch()
log('start', argv=sys.argv[1:], cwd=os.getcwd(), home=os.environ['HOME'],
    previewAgent=os.environ.get('PI_CODING_AGENT_DIR') if '--no-session' in sys.argv else None)
threading.Thread(target=controls, daemon=True).start()
try:
    for line in sys.stdin:
        c = json.loads(line)
        log('command', command=c)
        typ = c['type']
        data = {}
        if typ == 'prompt' and (BUSY or 'streamingBehavior' in c):
            if BUSY and c.get('streamingBehavior') == 'steer':
                # The command log records the full injection. Native acceptance
                # does not start a new turn or finish the one already running.
                resize = c['message'] == '/fixture-resize-steer' and c.get('images')
                mode = os.getenv('MOGU_TEST_STEER')
                pending = mode == 'pending' or c['message'] == '/fixture-pending-steer' or c['message'].startswith('/fixture-pending-steer ')
                if resize or mode == 'echo':
                    emit({'type': 'queue_update', 'steering': [c['message']], 'followUp': []})
                elif pending:
                    STEERING_QUEUE.append(c['message'])
                    emit({'type': 'queue_update', 'steering': list(STEERING_QUEUE), 'followUp': []})
                    if mode == 'streaming':
                        emit({'type': 'tool_execution_update', 'toolCallId': 't', 'partialResult': {}})
                    elif mode == 'replace-before-ack':
                        emit({'type': 'queue_update', 'steering': [], 'followUp': []})
                        STEERING_QUEUE[:] = ['external steer']
                        emit({'type': 'queue_update', 'steering': list(STEERING_QUEUE), 'followUp': []})
                emit({'type': 'response', 'id': c['id'], 'command': typ, 'success': True,
                      'data': {'disposition': 'queued'}})
                if pending and mode == 'replace-after-ack':
                    STEERING_QUEUE[:] = ['external steer']
                    emit({'type': 'queue_update', 'steering': list(STEERING_QUEUE), 'followUp': []})
                if resize or mode == 'echo':
                    emit({'type': 'queue_update', 'steering': [], 'followUp': []})
                    user = resized_user(c) if resize else entry('user', [{'type': 'text', 'text': c['message']}])
                    emit({'type': 'message_start', 'message': user['message']})
                    emit({'type': 'message_end', 'message': user['message']})
            else:
                emit({'type': 'response', 'id': c['id'], 'command': typ, 'success': False, 'error': 'Expected idle prompt'})
            continue
        if typ == 'extension_ui_response':
            if pending_prompt and c['id'] == 'fixture-dialog':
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
        if (typ == 'abort' and (ROOT / 'reject-abort').exists()
                or typ == 'clear_queue' and (ROOT / 'reject-clear').exists()
                or typ == 'get_state' and abort_acked.is_set() and (ROOT / 'abort-ack-only').exists()
                or typ == 'get_state' and cleared and (ROOT / 'reject-state-after-clear').exists()):
            emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': False, 'error': 'fixture rejected'})
            continue
        if typ == 'get_state':
            mode = os.getenv('MOGU_TEST_NATIVE_IDLE')
            data = {'model': MODEL, 'thinkingLevel': THINKING, 'sessionId': SESSION_ID, 'sessionName': NAME,
                    'sessionFile': str(SESSION_FILE), 'isStreaming': BUSY or mode == 'busy',
                    'isCompacting': mode == 'compacting', 'pendingMessageCount': len(STEERING_QUEUE)}
            if mode == 'pending':
                data['pendingMessageCount'] += 1
            elif mode == 'negative':
                data['pendingMessageCount'] = -1
            elif mode == 'malformed':
                del data['isStreaming']
            # Never count a state read during the held turn as the idle probe.
            if not BUSY and (ROOT / 'hold-controller-idle').exists():
                data['isStreaming'] = True
                (ROOT / 'controller-idle-probed').touch()
            if ABORT_BARRIER and abort_settled.is_set():
                if not (ROOT / 'allow-abort-idle').exists():
                    data['isStreaming'] = True
                    if abort_acked.is_set():
                        (ROOT / 'abort-probed-after-ack').touch()
                (ROOT / 'abort-idle-probed').touch()
            if (ROOT / 'change-writer').exists():
                data['sessionId'] = 'different-session'
            if 'MOGU_TEST_PI_STATE_THINKING' in os.environ:
                level = os.environ['MOGU_TEST_PI_STATE_THINKING']
                if level == 'omit':
                    data.pop('thinkingLevel', None)
                else:
                    data['thinkingLevel'] = json.loads(level)
            if RPC_OVERRIDES and not override_state(data):
                continue
        elif typ == 'get_entries':
            if (ROOT / 'hold-entries').exists():
                continue  # The writer closes before the terminal read returns.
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
            mode = os.getenv('MOGU_TEST_PI_PREVIEW')
            if mode == 'burst':
                for _ in range(2048):
                    emit({'type': 'extension_ui_request', 'method': 'setStatus', 'statusKey': 'init'})
            elif mode == 'interactive':
                emit({'type': 'extension_ui_request', 'method': 'confirm', 'id': 'pending'})
            elif mode == 'timeout':
                continue
            data = {'commands': [{'name': 'fixture-command', 'source': 'extension'}]}
        elif typ == 'get_available_models':
            if os.getenv('MOGU_TEST_PI_TEXT_ONLY') == '1':
                data = {'models': [dict(m, input=['text']) for m in MODELS]}
            else:
                data = {'models': MODELS}
        elif typ == 'get_available_thinking_levels':
            data = {'levels': model_levels(MODEL)}
        elif typ == 'set_thinking_level':
            gate = ROOT / 'hold-prompt-settings'
            if gate.is_fifo():
                # Controls can still deliver native lifecycle events while gated.
                mode = gate.read_bytes()
                if mode in (b'split-start', b'split-retry'):
                    split_start = 'armed'
                    split_retry = mode == b'split-retry'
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
                                         'moguFork': {'version': 1, 'sourceId': SESSION_ID, 'turn': 1,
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
        elif typ == 'prompt' and c['message'] == '/reject-prompt':
            emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': False, 'error': 'fixture rejected'})
            continue
        elif typ == 'prompt' and c['message'] == '/controller-before-ack':
            BUSY = True
            pending_prompt = c['id']
            emit({'type': 'agent_start'})
            emit({'type': 'message_update', 'assistantMessageEvent': {'type': 'text_delta', 'delta': 'draft'}})
            emit({'type': 'session_info_changed', 'name': 'draft sent'})
            continue
        elif typ == 'prompt' and c['message'] == '/controller-late-start':
            if split_start == 'awaiting-lf':
                split_start = None
                with LOCK:
                    print(flush=True)  # only the stale agent_start's LF was missing
                emit({'type': 'message_end', 'message': {'role': 'assistant', 'stopReason': 'error' if split_retry else 'stop',
                                                         'content': [{'type': 'text', 'text': 'foreign'}]}})
                if split_retry:
                    emit({'type': 'agent_end', 'turnId': 'other'})
                    emit({'type': 'auto_retry_start'})
                else:
                    emit({'type': 'agent_settled', 'turnId': 'other'})
                    emit({'type': 'session_info_changed', 'name': 'split settled'})
            # The test releases its own agent_start and agent_settled after the ACK.
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] in ('/fixture-hold', '/controller-hold', '/fixture-resize-hold'):
            BUSY = True
            if c['message'] == '/fixture-resize-hold':
                user = resized_user(c)
            else:
                user = entry('user', [{'type': 'text', 'text': c['message']}])
            emit({'type': 'agent_start'})
            if os.getenv('MOGU_TEST_SILENT_CONTROLLER_HOLD') != '1':
                emit({'type': 'message_end', 'message': user['message']})
            data = {'disposition': 'started'}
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
            user = entry('user', [{'type': 'text', 'text': c['message']}])
            emit({'type': 'agent_start'})
            emit({'type': 'message_end', 'message': user['message']})
            stream_cancel = threading.Event() if gate or c['message'] == '/mogu-stream-until-abort' else None
            stream = threading.Thread(target=slow_turn, args=(stream_cancel, gate), daemon=True)
            stream.start()
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] == '/mogu-worker':
            # Keep serving native RPC while the Worker tool is running.
            BUSY = True
            threading.Thread(target=worker_turn, args=(c['message'],), daemon=True).start()
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] == '/mogu-big':
            BUSY = True
            big_turn(c['message'])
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
            emit({'type': 'agent_settled', 'aborted': True})
            data = {'disposition': 'started'}
        elif typ == 'prompt' and c['message'] == '/ask':
            pending_prompt = c['id']
            emit({'type': 'extension_ui_request', 'id': 'fixture-dialog', 'method': 'confirm', 'title': 'Continue?'})
            continue
        elif typ == 'prompt' and (c['message'] == '/fixture-handled' or
                                  os.environ.get('MOGU_TEST_HANDLED_TRANSFER') == '1' and c['message'].endswith('/fixture-handled')):
            data = {'disposition': 'handled'}
        elif typ == 'prompt' and os.getenv('MOGU_TEST_PI_ACK') == 'started':
            BUSY = True
            emit({'type': 'response', 'id': c.get('id'), 'command': typ, 'success': True, 'data': {'disposition': 'started'}})
            started_cancel = threading.Event()
            started_thread = threading.Thread(target=run_started, args=(c['message'], c.get('images', []), started_cancel))
            started_thread.start()
            continue
        elif typ == 'prompt':
            # Persist and publish a complete synthetic turn; never execute text.
            log('settings_at_prompt', provider=MODEL['provider'], model=MODEL['id'], thinking=THINKING)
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
            if os.getenv('MOGU_TEST_RETRY') == '1':
                emit({'type': 'message_end', 'message': {'role': 'assistant', 'stopReason': 'error', 'content': [{'type': 'text', 'text': 'transient'}]}})
                emit({'type': 'agent_start'})
            extra = context_turn()
            for delta in ('Fixture ', 'prompt ', 'completed'):
                emit({'type': 'message_update', 'assistantMessageEvent': {
                    'type': 'text_delta', 'contentIndex': 0, 'delta': delta}})
                # The multi-page transcript fixture has its own browser
                # checkpoints. Keep every native delta without adding ~7s
                # of typing delay just to populate its history.
                if not c['message'].startswith('BULK_'):
                    time.sleep(.03)
            assistant = entry('assistant', [{'type': 'text', 'text': 'Fixture prompt completed'}], stopReason='stop', **extra)
            emit({'type': 'message_end', 'message': assistant['message']})
            BUSY = False
            emit({'type': 'agent_settled'})
            if stream_release is not None:
                continue  # already acknowledged
            data = {'disposition': 'started'}
        elif typ == 'clear_queue':
            cleared = list(STEERING_QUEUE)
            STEERING_QUEUE.clear()
            if cleared:
                emit({'type': 'queue_update', 'steering': [], 'followUp': []})
            if not (ROOT / 'malformed-clear').exists():
                data = {'steering': cleared, 'followUp': []}
        elif typ == 'abort':
            # Acknowledge the request but leave the turn running. A failed
            # state read must not be mistaken for a native end.
            if (ROOT / 'abort-ack-only').exists():
                abort_acked.set()
                emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': True})
                continue
            # Join before settlement so no deltas leak into the next turn.
            if started_thread is not None or stream_cancel is not None:
                stop_started()
                if stream_cancel is not None:
                    stream_cancel.set()
                    stream.join()
                    stream_cancel = None
                if not BUSY:  # Normal completion won the race with Abort.
                    emit({'type': 'response', 'command': typ, 'id': c['id'], 'success': True, 'data': {}})
                    continue
            BUSY = False
            if ABORT_BARRIER:
                abort_settled.set()
            emit({'type': 'agent_settled', 'aborted': True})
            if (ROOT / 'malformed-abort').exists():
                emit({'type': 'response', 'command': typ, 'id': c['id']})  # No success verdict.
                continue
            if ABORT_BARRIER:
                # Keep serving get_state while withholding the abort ACK.
                def abort_ack(request=c['id']):
                    while not (ROOT / 'allow-abort-ack').exists():
                        if STOP.wait(.01):
                            return
                    emit({'type': 'response', 'command': 'abort', 'id': request, 'success': True})
                    abort_acked.set()
                threading.Thread(target=abort_ack, daemon=True).start()
                continue
        else:
            emit({'type': 'response', 'id': c.get('id'), 'command': typ, 'success': False, 'error': 'Unsupported fake command: ' + typ})
            continue
        response = {'type': 'response', 'id': c.get('id'), 'command': typ, 'success': True, 'data': data}
        if split_start == 'armed' and typ == 'get_state':
            # One pipe write: the final settings readback and an unterminated start.
            split_start = 'awaiting-lf'
            start = {'type': 'agent_start', 'turnId': 'other'}
            with LOCK:
                os.write(sys.stdout.fileno(), (json.dumps(response) + '\n' + json.dumps(start)).encode())
            log('event', event=response)
            log('event', event=start)
            continue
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
    stop_started()
    if stream_cancel is not None:
        stream_cancel.set()
        stream.join()
    if (ROOT / 'shorten-on-exit').exists() and SESSION_FILE.exists():
        # Preserve a valid header and user on the same inode, lose the reply.
        with SESSION_FILE.open('r+b') as stream:
            stream.readline()
            stream.readline()
            stream.truncate(stream.tell())
    log('exit')
