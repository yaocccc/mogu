#!/usr/bin/env python3
"""Count actual turn/start frames on the synthetic server side, without bodies."""
import json
import os
from pathlib import Path
import runpy
import sys

# Production Codex deliberately does not forward Mogu's fixture variables.
root = Path.home().resolve(strict=True).parent
assert root.parent == Path('/tmp') and root.name.startswith('mogu-e2e.')
assert Path.home().resolve() == root / 'home'
assert Path(os.environ['CODEX_HOME']).resolve() == root / 'codex'
peer = root / 'codex-fixture-peer'
assert peer.resolve(strict=True) == peer and sys.argv[1:] == ['app-server']
pending = set()


def record(kind, frame, turn=None):
    fd = os.open(root / 'cx-wire-counts.jsonl', os.O_WRONLY | os.O_APPEND | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, 'a') as out:
        print(json.dumps(dict(kind=kind, pid=os.getpid(), rpc=frame['id'], turn=turn)), file=out, flush=True)
        os.fsync(out.fileno())


def inbound(lines):
    for line in lines:
        frame = json.loads(line)
        if frame.get('method') == 'turn/start':
            record('received', frame)
            assert frame['id'] not in pending
            pending.add(frame['id'])
        yield line


class Outbound:
    def __init__(self, raw):
        self.raw = raw
        self.partial = ''

    def write(self, value):
        self.partial += value
        while '\n' in self.partial:
            line, self.partial = self.partial.split('\n', 1)
            frame = json.loads(line)
            if 'method' not in frame and frame.get('id') in pending:
                pending.remove(frame['id'])
                turn = frame.get('result', {}).get('turn', {}).get('id')
                record('accepted' if turn else 'uncertain_or_rejected', frame, turn)
        return self.raw.write(value)

    def flush(self):
        self.raw.flush()


if __name__ == '__main__':
    sys.stdin = inbound(sys.stdin)
    sys.stdout = Outbound(sys.stdout)
    runpy.run_path(str(peer), run_name='__main__')
