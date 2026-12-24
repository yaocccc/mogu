"""Offline leased writer: materialize header and selected branch on first prompt only."""
import json
import os
from pathlib import Path
import sys
import time
import threading
import uuid

path = Path(sys.argv[1]).resolve(strict=True)
assert path.is_relative_to(Path(os.environ['MOGU_TEST_DIR']).resolve(strict=True))
assert path.stat().st_size == 0
sid = str(uuid.uuid4())
model = dict(provider='test', id='fixture-model')
thinking = ""
entries = []
pending = None
streaming = threading.Event()
output = threading.Lock()


def emit(**row):
    with output:
        print(json.dumps(row), flush=True)


def ack(q, **data):
    emit(type='response', command=q['type'], id=q['id'], success=True, data=data)


def persist(role, text):
    msg = dict(role=role, content=[dict(type='text', text=text)])
    if role == 'assistant':
        msg['stopReason'] = 'stop'
    row = dict(type='message', id=str(uuid.uuid4()), parentId=entries[-1]['id'] if entries else None, message=msg)
    with path.open('a') as out:
        if not entries:
            print(json.dumps(dict(type='session', id=sid, cwd=os.getcwd(), version=3)), file=out)
        print(json.dumps(row), file=out)
    entries.append(row)


def finish_turn():
    emit(type='message_update', assistantMessageEvent=dict(type='text_delta', contentIndex=0, delta='answer'))
    for state in ['start', 'update', 'end']:
        emit(type='tool_execution_' + state, toolCallId='tool-id', toolName='bash', args=dict(command='fixture'), isError=False)
    persist('assistant', 'verified answer')
    emit(type='message_end', message=entries[-1]['message'])
    streaming.clear()
    emit(type='agent_settled', aborted=False)


def finish_after_release():
    deadline = time.monotonic() + 10
    while not (root / 'pi-release-turn').exists() and time.monotonic() < deadline:
        time.sleep(0.01)
    finish_turn()


for line in sys.stdin:
    q = json.loads(line)
    typ = q['type']
    if typ == 'get_state':
        ack(q, sessionFile=str(path), sessionId=sid, cwd=os.getcwd(), model=model, thinkingLevel=thinking,
            pendingMessageCount=0, isStreaming=streaming.is_set(), isCompacting=False)
    elif typ == 'set_model':
        model = dict(provider=q['provider'], id=q['modelId'])
        ack(q, model=model)
    elif typ == 'set_thinking_level':
        thinking = q['level']
        ack(q)
    elif typ == 'get_commands':
        ack(q, commands=[])
    elif typ == 'abort' and os.getenv('MOGU_TEST_REJECT_ABORT') == '1':
        emit(type='response', command=typ, id=q['id'], success=False, error='auth demo-credential')
    elif typ == 'get_session_stats':
        ack(q, contextUsage=dict(tokens=0, contextWindow=65536))
    elif typ == 'get_available_models':
        ack(q, models=[model])
    elif typ == 'get_entries':
        ack(q, entries=entries, leafId=entries[-1]['id'] if entries else None)
    elif typ == 'prompt' and q['message'].startswith('/dialog '):
        pending = q
        scenario = q['message'].split()[1]
        method = 'confirm' if scenario in ('eof', 'timeout') else scenario
        fields = {'select': dict(options=['one', 'two']), 'confirm': dict(message='Proceed?'),
                  'input': dict(placeholder='name'), 'editor': dict(prefill='draft')}[method]
        emit(type='extension_ui_request', id='native-dialog', title='Fixture question', method=method, timeout=50 if scenario == 'timeout' else 30000, **fields)
        if scenario == 'eof':
            break
    elif typ == 'extension_ui_response':
        assert q['id'] == 'native-dialog' and pending
        with path.with_suffix('.answers').open('a') as out:
            print(json.dumps(q), file=out)
        ack(pending, disposition='handled')
        pending = None
    elif typ == 'prompt' and q['message'].endswith(('/fixture-handled', '/fixture-rejected')):
        with path.with_suffix('.negative').open('a') as out:
            print(q['id'], file=out)
        if q['message'].endswith('/fixture-handled'):
            ack(q, disposition='handled')
        else:
            emit(type='response', command=typ, id=q['id'], success=False, error='synthetic-native-error')
    elif typ == 'prompt' and q['message'] == '/handled':
        ack(q, disposition='handled')
    elif typ == 'prompt':
        first = not entries
        persist('user', q['message'])
        if first and os.getenv('MOGU_TEST_HOLD_TRANSFER_ACK') == '1':
            root = Path(os.environ['MOGU_TEST_DIR'])
            (root / 'pi-before-ack').touch()
            deadline = time.monotonic() + 10
            while not (root / 'pi-release-ack').exists() and time.monotonic() < deadline:
                time.sleep(0.01)
        streaming.set()
        ack(q, disposition='started')
        emit(type='agent_start')
        emit(type='message_update', assistantMessageEvent=dict(type='text_delta', contentIndex=0, delta='verified '))
        if first and os.getenv('MOGU_TEST_HOLD_TRANSFER_ACK') == '1':
            threading.Thread(target=finish_after_release, daemon=True).start()
        else:
            finish_turn()
    else:
        emit(type='response', command=typ, id=q['id'], success=False)
