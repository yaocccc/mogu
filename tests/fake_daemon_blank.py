#!/usr/bin/env python3
"""Minimal Pi RPC fixture with native file semantics, for daemon tests.

Unlike fake_rpc.py it starts without history. Like Pi's SessionManager it
writes only the session header when handed an explicit empty file, appends
settings entries, and writes a conversation only when a prompt arrives. It
rejects unknown models with an error response. It never calls Pi, a model or
any tool; files stay inside $MOGU_TEST_DIR.
"""
import json
import os
import pathlib
import sys
import time

ROOT = pathlib.Path(os.environ['MOGU_TEST_DIR'])
PID = os.getpid()
MODELS = [{'id': id, 'name': id, 'provider': 'test', 'contextWindow': 1000}
          for id in ('blank-model', 'blank-second')]
MODEL = MODELS[0]
THINKING = 'medium'
FILE = pathlib.Path(sys.argv[sys.argv.index('--session') + 1]).resolve()
if not FILE.is_relative_to(ROOT.resolve()):
    raise ValueError('fixture sessions must stay inside MOGU_TEST_DIR')
ENTRIES = []
SESSION_ID = str(PID)


def log(kind, **data):
    with (ROOT / 'blank.jsonl').open('a', encoding='utf-8') as f:
        f.write(json.dumps(dict(kind=kind, pid=PID, **data)) + '\n')


def append(item):
    with FILE.open('a', encoding='utf-8') as f:
        f.write(json.dumps(item) + '\n')


def add(item):
    item = dict(item, id=f'b{len(ENTRIES)}', parentId=ENTRIES[-1]['id'] if ENTRIES else None)
    ENTRIES.append(item)
    append(item)
    return item


def emit(event):
    print(json.dumps(event), flush=True)


if FILE.exists() and FILE.stat().st_size > 0:
    header, *ENTRIES = [json.loads(line) for line in FILE.read_text().splitlines() if line.strip()]
    SESSION_ID = header['id']
elif FILE.exists():
    append({'type': 'session', 'version': 3, 'id': SESSION_ID, 'cwd': os.getcwd(),
            'timestamp': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())})
log('start', file=str(FILE))

for line in sys.stdin:
    c = json.loads(line)
    typ, data, error = c['type'], {}, None
    log('command', command=c)
    if typ == 'get_state':
        data = {'model': MODEL, 'thinkingLevel': THINKING, 'sessionId': SESSION_ID, 'sessionFile': str(FILE),
                'isStreaming': False, 'isCompacting': False, 'pendingMessageCount': 0}
    elif typ == 'get_entries':
        data = {'entries': ENTRIES, 'leafId': ENTRIES[-1]['id'] if ENTRIES else None}
    elif typ == 'get_session_stats':
        data = {'tokens': {'input': 0, 'output': 0, 'total': 0}, 'cost': 0}
    elif typ == 'get_commands':
        data = {'commands': []}
    elif typ == 'get_available_models':
        data = {'models': MODELS}
    elif typ == 'get_available_thinking_levels':
        data = {'levels': ['off', 'low', 'medium', 'high']}
    elif typ == 'set_model':
        found = [m for m in MODELS if m['provider'] == c['provider'] and m['id'] == c['modelId']]
        if not found:
            error = 'Model not found: %s/%s' % (c['provider'], c['modelId'])
        else:
            MODEL = found[0]
            add({'type': 'model_change', 'provider': MODEL['provider'], 'modelId': MODEL['id']})
            data = {'model': MODEL, 'thinkingLevel': THINKING}
    elif typ == 'set_thinking_level':
        THINKING = c['level']
        add({'type': 'thinking_level_change', 'thinkingLevel': THINKING})
    elif typ == 'prompt':
        user = add({'type': 'message', 'message': {'role': 'user', 'content': [{'type': 'text', 'text': c['message']}], 'timestamp': 1}})
        emit({'type': 'agent_start'})
        emit({'type': 'message_end', 'message': user['message']})
        reply = add({'type': 'message', 'message': {'role': 'assistant', 'content': [{'type': 'text', 'text': 'Blank reply'}],
                                                    'provider': MODEL['provider'], 'model': MODEL['id'], 'stopReason': 'stop', 'timestamp': 2}})
        emit({'type': 'message_end', 'message': reply['message']})
        emit({'type': 'agent_settled'})
        data = {'disposition': 'handled'}
    elif typ in ('abort', 'clear_queue'):
        data = {'steering': [], 'followUp': []} if typ == 'clear_queue' else {}
    else:
        error = 'Unsupported fake command: ' + typ
    if error:
        emit({'type': 'response', 'id': c.get('id'), 'command': typ, 'success': False, 'error': error})
    else:
        emit({'type': 'response', 'id': c.get('id'), 'command': typ, 'success': True, 'data': data})
log('exit')
