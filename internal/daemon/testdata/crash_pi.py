#!/usr/bin/env python3
"""Synthetic Pi with durable, countable side effects and two native barriers."""
import json
import os
from pathlib import Path
import runpy
import select
import sys
import uuid

root = Path(os.environ['MOGU_TEST_DIR']).resolve(strict=True)
assert root.parent.match('/tmp/mogu-e2e.??????') and root.name.startswith('mogu-e2e.crash-')
assert Path.cwd() == root and Path.home() == root / 'home'
path = Path(sys.argv[sys.argv.index('--session') + 1]).resolve(strict=True)
assert path.is_relative_to(root / 'agent' / 'sessions')


def append(event, **fields):
    # One native process, append on every execution: never suppress a duplicate.
    with (root / 'native.jsonl').open('a', encoding='utf8') as f:
        f.write(json.dumps(dict(event=event, pid=os.getpid(), **fields)) + '\n')
        f.flush()
        os.fsync(f.fileno())


def barrier(point):
    if os.environ['CRASH_POINT'] == point:
        (root / 'reached').write_text(point)
        # Wait for loss of the actual RPC parent, never an arbitrary PID.
        poll = select.poll()
        poll.register(sys.__stdin__, select.POLLHUP | select.POLLERR)
        if not poll.poll(15000):
            raise RuntimeError('RPC parent still present at native barrier')
        raise SystemExit(0)


class InputReader:
    def __iter__(self):
        for line in sys.__stdin__:
            command = json.loads(line)
            if command.get('type') == 'prompt':
                append('receive', receipt=command['id'])
                barrier('received_before_effect')
            yield line


class ReceiptWriter:
    def write(self, text):
        if text.startswith('{'):
            e = json.loads(text)
            if e.get('type') == 'agent_start':
                # fake_rpc has persisted the first user entry, but mogud has
                # received neither a stream event nor the prompt receipt.
                barrier('first_saved_before_events')
            if e.get('command') == 'prompt' and e.get('success') and e.get('type') == 'response':
                # Simulated non-idempotent tool effect in the native process;
                # happens after the saved user/assistant entries, before ACK.
                # This crash fixture models a model run, not an extension-only
                # handled request. Keep the actual correlated id and barriers.
                e['data'] = {'disposition': 'started'}
                text = json.dumps(e)
                append('effect', receipt=e['id'], file=str(path))
                barrier('native_accept_before_ack')
        return sys.__stdout__.write(text)

    def flush(self):
        sys.__stdout__.flush()


try:
    if not path.stat().st_size:
        identity = str(uuid.uuid4())
        with path.open('a') as f:
            f.write(json.dumps(dict(type='session', id=identity, cwd=str(root), version=3)) + '\n')
        append('create', native=identity)
        barrier('created_before_identity')
    sys.stdin = InputReader()
    sys.stdout = ReceiptWriter()
    runpy.run_path(str(root / 'fake_rpc.py'), run_name='__main__')
finally:
    append('exit')
