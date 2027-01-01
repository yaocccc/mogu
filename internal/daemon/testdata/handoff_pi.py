#!/usr/bin/env python3
"""Empty-session Pi RPC entry point delegating to tests/fake_rpc.py (or reserved_pi.py)."""
import os
from pathlib import Path
import runpy
import sys

preview = '--no-session' in sys.argv
path = None if preview else Path(sys.argv[sys.argv.index('--session') + 1]).resolve(strict=True)
if not preview and not path.is_relative_to(Path(os.environ['MOGU_TEST_DIR']).resolve(strict=True)):
    raise ValueError('not a fixture session')
if not preview and (os.environ.get('MOGU_TEST_DEFER_PI_HEADER') == '1' or '--fixture-reserved' in sys.argv):
    fixture = Path(__file__).with_name('reserved_pi.py')
    sys.argv[1:] = [str(path)]
else:
    os.environ['MOGU_TEST_EMPTY_SESSION'] = '1'
    fixture = Path(__file__).resolve().parents[3] / 'tests' / 'fake_rpc.py'

# One isolated process per writer, without a second interpreter startup.
runpy.run_path(str(fixture), run_name='__main__')
