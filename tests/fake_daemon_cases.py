#!/usr/bin/env python3
"""Fault-injecting proxy around tests/fake_rpc.py for daemon tests.

It runs fake_rpc.py as a child with the same arguments and relays the JSONL
streams unchanged, except where $MOGU_TEST_DIR/proxy.json asks otherwise. The
file is re-read for every command so a test can change behaviour while Pi runs:

  "flood": N            one-shot: before the next get_state response, emit N
                        harmless events (the key is removed once consumed)
  "state": {...}        merged into every get_state response (identity drift)
  "commands": <json>    replaces the data of every get_commands response
  "stats_delay": secs   delay every get_session_stats response
  "stats_fence": true   report the call number after each delayed stats reply
  "stats_step": true    contextUsage.tokens = 10000 * <get_session_stats calls>

Like fake_rpc.py it never calls Pi, a model or any tool.
"""
import json
import os
import pathlib
import subprocess
import sys
import threading

HERE = pathlib.Path(__file__).resolve().parent
ROOT = pathlib.Path(os.environ['MOGU_TEST_DIR'])
CONFIG = ROOT / 'proxy.json'
OUT = threading.Lock()
PENDING = {}  # request id -> command type
PENDING_LOCK = threading.Lock()
STATS_CALLS = 0


def config(consume=None):
    try:
        data = json.loads(CONFIG.read_text())
    except (OSError, ValueError):
        return {}
    if consume and consume in data:
        rest = dict(data)
        del rest[consume]
        tmp = CONFIG.with_suffix('.tmp')
        tmp.write_text(json.dumps(rest))
        tmp.replace(CONFIG)
    return data


def write(record):
    with OUT:
        sys.stdout.write(json.dumps(record) + '\n')
        sys.stdout.flush()


def delayed_stats(record, number, fence):
    write(record)
    if fence:
        write(dict(type='extension_ui_request', method='setStatus',
                   statusKey='stats-reply', statusText=str(number)))


def relay_out(child):
    global STATS_CALLS
    for line in child.stdout:
        line = line.decode()
        try:
            record = json.loads(line)
        except ValueError:
            continue
        if record.get('type') == 'response':
            with PENDING_LOCK:
                kind = PENDING.pop(record.get('id'), None)
            if kind == 'get_state':
                cfg = config('flood')
                for i in range(int(cfg.get('flood', 0))):
                    write({'type': 'mogu_fixture_noise', 'index': i})
                if record.get('success') and isinstance(record.get('data'), dict):
                    record['data'].update(cfg.get('state', {}))
            elif kind == 'get_commands':
                cfg = config()
                if 'commands' in cfg:
                    record['data'] = cfg['commands']
            elif kind == 'get_session_stats':
                cfg = config()
                STATS_CALLS += 1
                if cfg.get('stats_step') and isinstance(record.get('data'), dict):
                    usage = record['data'].setdefault('contextUsage', {})
                    usage['tokens'] = 10000 * STATS_CALLS
                delay = float(cfg.get('stats_delay', 0))
                if delay:
                    # Do not hold up unrelated output: answer from a timer.
                    threading.Timer(delay, delayed_stats, (record, STATS_CALLS, cfg.get('stats_fence'))).start()
                    continue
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
                if command.get('id'):
                    with PENDING_LOCK:
                        PENDING[command['id']] = command.get('type')
            except ValueError:
                pass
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
