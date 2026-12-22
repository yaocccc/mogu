"""Run the merge-candidate full gates inside the CPU budget chosen by local-cpu.sh."""

import os
from pathlib import Path
import shutil
import signal
import subprocess
import tempfile
import time


# Command-line make variables also travel in MAKEFLAGS to recursive makes.
for key in ("MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS", "MAKEOVERRIDES", "MAKEFILES",
            "PKG", "RUN", "JOBS", "MOGU_E2E_JOBS"):
    os.environ.pop(key, None)

budget = int(os.environ["MOGU_CPUS"])
cores = sorted(os.sched_getaffinity(0))[:budget] if hasattr(os, "sched_getaffinity") else []
parallel = len(cores) > 2 and shutil.which("taskset") is not None
if not parallel:
    print("Insufficient CPUs or no taskset affinity; running all gates serially.")
# Balance Go (-race) and browser E2E so neither branch dominates the wall clock,
# without oversubscribing Go -race shards (which run alongside TUI and other packages).
e2e_count = min(5, max(2, (len(cores) * 2 + 2) // 5)) if parallel else 2
go_count = len(cores) - e2e_count if parallel else budget
jobs = max(1, min(12, (go_count * 2 + 1) // 3))
logs = Path(tempfile.mkdtemp(prefix="mogu-verify-"))
print(f"Logs: {logs} (Go: {go_count} CPUs, JOBS={jobs}; E2E: {e2e_count} CPUs)")
started = time.monotonic()
active = {}
failed = False
interrupted = 0


def interrupt(signum, frame):
    # Don't raise between spawning a child and registering its process group.
    global interrupted
    interrupted = signum


for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, interrupt)


def start(name, command, cpus=budget, mask=None, **env):
    if interrupted:
        raise SystemExit(128 + interrupted)
    if mask:
        command = ["taskset", "-c", ",".join(map(str, mask)), *command]
    print(f"{name}: starting {' '.join(command)}")
    env = dict(os.environ, MOGU_CPUS=str(cpus), _MOGU_LOCAL_CPUS=str(cpus), **env)
    with (logs / f"{name}.log").open("w") as log:
        try:
            child = subprocess.Popen(command, env=env, stdout=log, stderr=subprocess.STDOUT,
                                     start_new_session=True)
            active[name] = child, time.monotonic()
        except OSError as error:
            print(error, file=log)
            finish(name, 127, 0)


def finish(name, code, elapsed):
    global failed
    failed |= code != 0
    (logs / f"{name}.exit").write_text(f"{code}\n")
    print(f"{name}: exit {code} ({elapsed:.1f}s)")


def wait(name):
    while name in active:
        if interrupted:
            raise SystemExit(128 + interrupted)
        for key, (child, begin) in list(active.items()):
            if child.poll() is not None:
                del active[key]
                finish(key, child.returncode, time.monotonic() - begin)
        if name in active:
            time.sleep(0.1)


try:
    start("docs", ["python3", "tests/check-docs.py"])
    wait("docs")
    start("web", ["npm", "--prefix", "web", "test"])
    wait("web")
    start("web-build", ["npm", "--prefix", "web", "run", "build"])
    wait("web-build")
    # Keep the CI suite concurrency even on a single inherited CPU. In serial
    # mode no taskset is applied here, so the caller's affinity never widens.
    start("e2e", ["npm", "--prefix", "web", "run", "e2e"], e2e_count,
          cores[go_count:] if parallel else None, MOGU_E2E_SHOTS="0")
    if not parallel:
        wait("e2e")
    # Go -race executes every Go test with race detection (no !race tests exist).
    start("test-race", ["make", "test-race"], go_count, cores[:go_count] if parallel else None, JOBS=str(jobs))
    wait("test-race")
    wait("e2e")
finally:
    # Signal whole groups, including npm/make children. Give sandbox traps time to run.
    for sig in (signal.SIGTERM, signal.SIGKILL):
        for child, _ in active.values():
            try:
                os.killpg(child.pid, sig)
            except ProcessLookupError:
                pass
        if active and sig == signal.SIGTERM:
            time.sleep(3)
    for name, (child, begin) in active.items():
        finish(name, child.wait(), time.monotonic() - begin)
    print(f"Total: {time.monotonic() - started:.1f}s; logs: {logs}")

raise SystemExit(128 + interrupted if interrupted else int(failed))
