#!/usr/bin/env python3
"""Codex Fast capability proxy around tests/fake_rpc.py for daemon tests.

It runs fake_rpc.py as a child and relays the JSONL streams, but answers the
pi-ui bridge methods codex-fast.get/apply/set itself, like the optional
codex-fast extension behind pi-ui would. Other bridge methods (e.g.
session.activity) still reach fake_rpc.py. $MOGU_TEST_DIR/codex.json is
re-read for every command:

  "mode": "normal"    get/apply/set work (default)
          "missing"   bridge present, capability absent (code "unavailable")
          "absent"    no bridge advertised at all
          "noapply"   an older capability without codex-fast.apply
          "readonly"  codex-fast.set fails (code "save-failed")
          "badget"    codex-fast.get fails (code "broken")
  "hang": [methods]   never answer these methods (outcome unknown)
  "slow": [methods]   answer these methods after "slowSeconds" (default 0.5)
                      on a separate thread (a save that stays in flight)

Like the extension, a level starts from $PI_CODING_AGENT_DIR/codex-fast.json,
set persists it there and emits the codex.settings-saved fact; apply changes
memory only. Every call is logged to $MOGU_TEST_DIR/codex-calls.jsonl.
It never calls Pi, a model or any tool.
"""
import json
import os
import pathlib
import subprocess
import sys
import threading
import time

HERE = pathlib.Path(__file__).resolve().parent
ROOT = pathlib.Path(os.environ['MOGU_TEST_DIR'])
AGENT = pathlib.Path(os.environ.get('PI_CODING_AGENT_DIR', str(ROOT / 'agent')))
SAVED = AGENT / 'codex-fast.json'
LEVELS = ['normal', 'fast', 'ultrafast']
OUT = threading.Lock()
PENDING = {}
PENDING_LOCK = threading.Lock()


def config():
    try:
        return json.loads((ROOT / 'codex.json').read_text())
    except (OSError, ValueError):
        return {}


def startup_level():
    try:
        data = json.loads(SAVED.read_text())
    except (OSError, ValueError):
        return 'normal'
    if data.get('level') in LEVELS:
        return data['level']
    if data.get('ultrafast'):
        return 'ultrafast'
    return 'fast' if data.get('fast') else 'normal'


LEVEL = startup_level()


def write(record):
    with OUT:
        sys.stdout.write(json.dumps(record) + '\n')
        sys.stdout.flush()


def log(method, level):
    with open(ROOT / 'codex-calls.jsonl', 'a') as f:
        f.write(json.dumps({'pid': os.getpid(), 'method': method, 'level': level}) + '\n')


def notify(message):
    write({'type': 'extension_ui_request', 'method': 'notify', 'message': message})


def codex(command, request):
    cfg = config()
    method = request.get('method')
    level = (request.get('params') or {}).get('level')
    log(method, level)
    if method in cfg.get('slow', []):
        def later():
            time.sleep(cfg.get('slowSeconds', 0.5))
            answer(cfg, method, level, command, request)
        threading.Thread(target=later, daemon=True).start()
        return
    answer(cfg, method, level, command, request)


def answer(cfg, method, level, command, request):
    global LEVEL
    mode = cfg.get('mode', 'normal')
    if method not in cfg.get('hang', []):
        reply = {'id': request['id']}
        if mode == 'missing' or (mode == 'noapply' and method == 'codex-fast.apply'):
            reply['error'] = {'code': 'unavailable', 'message': 'Extension method unavailable: ' + method}
        elif mode == 'badget' and method == 'codex-fast.get':
            reply['error'] = {'code': 'broken', 'message': 'get failed'}
        elif mode == 'readonly' and method == 'codex-fast.set':
            reply['error'] = {'code': 'save-failed', 'message': 'disk readonly'}
        elif method in ('codex-fast.set', 'codex-fast.apply') and level not in LEVELS:
            reply['error'] = {'code': 'invalid-level', 'message': 'Invalid Codex level: ' + str(level)}
        else:
            if method in ('codex-fast.set', 'codex-fast.apply'):
                LEVEL = level
            if method == 'codex-fast.set':
                SAVED.parent.mkdir(parents=True, exist_ok=True)
                SAVED.write_text(json.dumps({'level': LEVEL}))
                notify('pi-goui:event:v1:' + json.dumps({'name': 'codex.settings-saved', 'data': {'level': LEVEL}}))
            reply['result'] = {'level': LEVEL, 'levels': LEVELS}
        notify('pi-ui:rpc:v1:' + json.dumps(reply))
    write({'type': 'response', 'command': 'prompt', 'id': command.get('id'), 'success': True,
           'data': {'disposition': 'handled'}})


def relay_out(child):
    for line in child.stdout:
        try:
            record = json.loads(line.decode())
        except ValueError:
            continue
        if record.get('type') == 'response':
            with PENDING_LOCK:
                kind = PENDING.pop(record.get('id'), None)
            data = record.get('data')
            if kind == 'get_commands' and config().get('mode', 'normal') != 'absent' and isinstance(data, dict) \
                    and isinstance(data.get('commands'), list) \
                    and not any(c.get('name') == 'pi-ui-rpc' for c in data['commands']):
                data['commands'].append({'name': 'pi-ui-rpc', 'source': 'extension'})
        write(record)


def main():
    child = subprocess.Popen([sys.executable, str(HERE / 'fake_rpc.py'), *sys.argv[1:]],
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    reader = threading.Thread(target=relay_out, args=(child,), daemon=True)
    reader.start()
    try:
        for line in sys.stdin:
            try:
                command = json.loads(line)
            except ValueError:
                command = {}
            message = command.get('message') if command.get('type') == 'prompt' else None
            if isinstance(message, str) and message.startswith('/pi-ui-rpc '):
                try:
                    request = json.loads(message.partition(' ')[2])
                except ValueError:
                    request = {}
                if str(request.get('method', '')).startswith('codex-fast.'):
                    codex(command, request)
                    continue
            if command.get('id'):
                with PENDING_LOCK:
                    PENDING[command['id']] = command.get('type')
            child.stdin.write(line.encode())
            child.stdin.flush()
    finally:
        try:
            child.stdin.close()
        except OSError:
            pass
        child.wait()
        reader.join(timeout=2)


main()
