#!/usr/bin/env python3
"""Observe native writer lifetimes; a collision fails immediately (never waits)."""
import fcntl
import json
import os
from pathlib import Path
import runpy
import sys

here = Path(__file__).resolve().parent
codex = sys.argv[1:] == ['app-server']
root = (Path(os.environ['CODEX_HOME']).parent if codex else Path(os.environ['MOGU_TEST_DIR'])).resolve(strict=True)
assert root.parent == Path('/tmp') and root.name.startswith('mogu-e2e.')
lease = None


def writer(kind):
    global lease
    if lease is not None:
        return
    lease = (root / 'writer-probe.lock').open('a')
    # A failure is visible in the journal and fails the native request. This
    # cannot turn an overlapping start into a passing serialized handoff.
    with (root / 'writers').open('a') as log:
        try:
            fcntl.flock(lease, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print('overlap', file=log)
            raise
        print(kind, file=log)
    os.set_inheritable(lease.fileno(), True)


if not codex:
    writer('pi')
    os.execv(sys.executable, [sys.executable, str(here / 'handoff_pi.py'), *sys.argv[1:]])


# Metadata initialize/list/read use separate processes and are not writers.
# Observe the frame before the fixture can create, resume or send anything.
class Input:
    def __init__(self, stream):
        self.stream = stream

    def __iter__(self):
        for line in self.stream:
            if json.loads(line).get('method') in ('thread/start', 'thread/resume', 'turn/start'):
                writer('codex')
            yield line


sys.stdin = Input(sys.stdin)
runpy.run_path(str(here.parents[2] / 'tests' / 'fake_codex_app_server.py'), run_name='__main__')
