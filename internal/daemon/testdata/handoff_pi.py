#!/usr/bin/env python3
"""Synthetic Pi for handoff tests: start with an empty native branch, not
fake_rpc.py's prepopulated demo conversation. All protocol handling uses the
same subprocess fixture as the legacy Pi tests; no real Pi/model is called.
"""
import json
import os
import runpy
from pathlib import Path
import sys
import uuid

path = Path(sys.argv[sys.argv.index('--session') + 1]).resolve(strict=True)
if not path.is_relative_to(Path(os.environ['MOGU_TEST_DIR']).resolve(strict=True)):
    raise ValueError('not a fixture session')
if os.environ.get('MOGU_TEST_DEFER_PI_HEADER') == '1' or '--fixture-reserved' in sys.argv:
    peer = Path(__file__).with_name('reserved_pi.py')
    os.execv(sys.executable, [sys.executable, str(peer), str(path)])
if path.stat().st_size == 0:
    with path.open('a', encoding='utf-8') as stream:
        stream.write(json.dumps({'type': 'session', 'id': str(uuid.uuid4()),
                                 'version': 3, 'cwd': os.getcwd()}) + '\n')
fixture = Path(__file__).resolve().parents[3] / 'tests' / 'fake_rpc.py'
# The legacy synchronous fixture ACKs ordinary inputs after persistence. Keep
# that ordering (crash/reconcile tests rely on it), but report the actual run
# disposition. Extension commands still return their original handled ACK.
ordinary = set()


class InputReader:
    def __iter__(self):
        for line in sys.__stdin__:
            q = json.loads(line)
            if q['type'] == 'prompt' and (not q['message'].startswith('/') or q['message'] in ('/mogu-big', '/fixture-hold')):
                if not (os.getenv('MOGU_TEST_HANDLED_TRANSFER') == '1' and q['message'].endswith('/fixture-handled')):
                    ordinary.add(q['id'])
                    system = os.getenv('MOGU_TEST_PI_SYSTEM')
                    if system in ('1', 'unverified'):
                        # Pi 1.10 appends a system patch before the first user
                        # message. Use fake_rpc's writer for both RPC and disk.
                        peer = sys.modules['__main__']
                        if not any(e['type'] == 'message' for e in peer.ENTRIES):
                            # Nonempty system content is not a settings patch:
                            # the turn completes but cannot prove FirstUserAt.
                            body = 'unexpected content' if system == 'unverified' else ''
                            peer.entry('system', body, sections={'identity': 'Fixture agent'})
            yield line


class OutputWriter:
    def write(self, text):
        if text.startswith('{'):
            e = json.loads(text)
            if e.get('command') == 'get_state' and (Path(os.environ['MOGU_TEST_DIR']) / 'change-writer').exists():
                e['data']['sessionId'] = 'different-session'
                text = json.dumps(e)
            if e.get('command') == 'get_state' and 'MOGU_TEST_PI_STATE_THINKING' in os.environ:
                level = os.environ['MOGU_TEST_PI_STATE_THINKING']
                if level == 'omit':
                    e['data'].pop('thinkingLevel', None)
                else:
                    e['data']['thinkingLevel'] = json.loads(level)
                text = json.dumps(e)
            if e.get('command') == 'get_available_models' and os.getenv('MOGU_TEST_PI_TEXT_ONLY') == '1':
                for model in e['data']['models']:
                    model['input'] = ['text']
                text = json.dumps(e)
            if e.get('command') == 'prompt' and e.get('id') in ordinary:
                ordinary.remove(e['id'])
                if e.get('data') == {'disposition': 'handled'}:
                    e['data'] = {'disposition': 'started'}
                    text = json.dumps(e)
        return sys.__stdout__.write(text)

    def flush(self):
        sys.__stdout__.flush()


sys.stdin = InputReader()
sys.stdout = OutputWriter()
runpy.run_path(str(fixture), run_name='__main__')
if (Path(os.environ['MOGU_TEST_DIR']) / 'shorten-on-exit').exists():
    # Preserve a valid header and user on the same inode, lose the reply.
    with path.open('r+b') as stream:
        stream.readline()
        stream.readline()
        stream.truncate(stream.tell())
