#!/usr/bin/env python3
"""Empty-session Pi RPC entry point delegating to tests/fake_rpc.py (or reserved_pi.py)."""
import os
from pathlib import Path
import sys

path = Path(sys.argv[sys.argv.index('--session') + 1]).resolve(strict=True)
if not path.is_relative_to(Path(os.environ['MOGU_TEST_DIR']).resolve(strict=True)):
    raise ValueError('not a fixture session')
if os.environ.get('MOGU_TEST_DEFER_PI_HEADER') == '1' or '--fixture-reserved' in sys.argv:
    peer = Path(__file__).with_name('reserved_pi.py')
    os.execv(sys.executable, [sys.executable, str(peer), str(path)])
os.environ['MOGU_TEST_EMPTY_SESSION'] = '1'
fixture = Path(__file__).resolve().parents[3] / 'tests' / 'fake_rpc.py'
os.execv(sys.executable, [sys.executable, str(fixture), *sys.argv[1:]])
