#!/usr/bin/env python3
"""Use the real stdio fixture; control only the history visible to thread/read.
The writer journal and its native turn/start reply are never changed.
"""
import copy
import io
import json
from pathlib import Path
import runpy
import sys
import time

stdin = sys.stdin
sys.stdin = io.StringIO('')
try:
    fixture = runpy.run_path(str(Path(__file__).resolve().parents[3] / 'tests/fake_codex_app_server.py'))
finally:
    sys.stdin = stdin
handle = fixture['handle']
public = fixture['public']


def history(t, turns):
    out = public(t, turns)
    if method != 'thread/read':
        return out
    mode = fixture['cfg']().get('readback')
    if mode == 'wrong-branch':
        # Keep cursor, input and turn IDs; the prior root fingerprint changes.
        out['sessionId'] = '6c55d92b-c8a9-4e17-8000-0123456789ac'
    if not turns or not out['turns']:
        return out
    out = copy.deepcopy(out)
    turn = out['turns'][0]
    if mode == 'held-flush':
        here = fixture['HOME']
        (here / 'reader-waiting').touch()
        deadline = time.monotonic() + 8
        while not (here / 'release-reader').exists():
            if time.monotonic() >= deadline:
                (here / 'gate-timed-out').touch()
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


handle.__globals__['public'] = history
for line in stdin:
    msg = json.loads(line)
    method = msg.get('method')
    handle(msg)
