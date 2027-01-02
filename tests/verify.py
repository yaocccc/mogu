"""Run the full local gate, or its Go and Web slices on separate CI machines."""

import argparse
import os
from pathlib import Path
import shutil
import signal
import subprocess
import tempfile
import time


parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--only", choices=("go", "web"), help="CI slice (docs run in a separate job)")
only = parser.parse_args().only
go, web = only != "web", only != "go"

# Command-line make variables also travel in MAKEFLAGS to recursive makes.
for key in ("MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS", "MAKEOVERRIDES", "MAKEFILES",
            "PKG", "RUN", "JOBS", "RACE", "BASE", "E2E", "PLAN", "MOGU_E2E_JOBS", "MOGU_STRESS"):
    os.environ.pop(key, None)

budget = int(os.environ.get("MOGU_CPUS") or os.cpu_count() or 1)
if hasattr(os, "sched_getaffinity"):
    budget = min(budget, len(os.sched_getaffinity(0)))
parallel = budget > 2 and shutil.which("taskset") is not None
if not parallel:
    print("Small budget or no taskset; running gates serially.")
# Budget *workers*, not disjoint CPU masks. Keep local-cpu.sh's inherited
# affinity: a browser burst or the last slow Go shard can use idle cores.
split = parallel and not only
web_cpus = max(2, budget * 3 // 7) if split else budget
go_cpus = budget - web_cpus if split else budget
jobs = min(12, (go_cpus * 3 + 3) // 4)
logs = Path(tempfile.mkdtemp(prefix="mogu-verify-")).resolve()
build = logs / "build"
build.mkdir(mode=0o700)
print(f"Logs: {logs} (budget: {budget} CPUs; Go: {go_cpus}, JOBS={jobs}; Web: {web_cpus})")
started = time.monotonic()
active = {}
results = {}
interrupted = 0


def interrupt(signum, frame):
    # Don't raise between spawning a child and registering its process group.
    global interrupted
    interrupted = signum


for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, interrupt)


def finish(name, code, elapsed):
    if name == "gofmt" and not code and (logs / "gofmt.log").stat().st_size:
        code = 1
    results[name] = code
    (logs / f"{name}.exit").write_text(f"{code}\n")
    print(f"{name}: exit {code} ({elapsed:.1f}s)")
    if code and os.environ.get("GITHUB_ACTIONS") == "true":
        print((logs / f"{name}.log").read_text(errors="replace"))


def wait(name):
    # Reap short-lived gates promptly, then keep the usual interrupt cadence.
    delay = 0.001
    while name in active:
        if interrupted:
            raise SystemExit(128 + interrupted)
        for key, (child, begin) in list(active.items()):
            if child.poll() is not None:
                del active[key]
                finish(key, child.returncode, time.monotonic() - begin)
        if name in active:
            time.sleep(delay)
            delay = min(delay * 2, 0.05)


def run(name, command, cpus=budget, needs=(), **env):
    for key in needs:
        wait(key)
        if results[key]:
            # Never substitute stale repo artifacts for a failed producer.
            (logs / f"{name}.log").write_text(f"blocked by {key}\n")
            finish(name, 125, 0)
            return
    if interrupted:
        raise SystemExit(128 + interrupted)
    print(f"{name}: starting {' '.join(command)}")
    env = dict(os.environ, MOGU_CPUS=str(cpus), _MOGU_LOCAL_CPUS=str(cpus), **env)
    with (logs / f"{name}.log").open("w") as log:
        try:
            child = subprocess.Popen(command, env=env, stdout=log, stderr=subprocess.STDOUT,
                                     start_new_session=True)
            active[name] = child, time.monotonic()
        except OSError as error:
            print(error, file=log, flush=True)
            finish(name, 127, 0)
    if not parallel:
        wait(name)


try:
    if web:
        run("web", ["npm", "--prefix", "web", "test"], web_cpus)
        # On small runners the first timed Vue imports otherwise compete
        # with cold Go and TypeScript builds. Don't extend test deadlines.
        if budget <= 4:
            wait("web")
    # Each consumer gets a path by argument, never an inherited env var.
    run("go-build", ["go", "build", "-o", f"{build}/", "./cmd/mogud"] + (["./cmd/mogu"] if go else []), go_cpus)
    if web:
        run("web-build", ["npm", "--prefix", "web", "run", "build", "--",
                          "--outDir", f"{build}/dist", "--emptyOutDir"], web_cpus)
    if not only:
        run("docs", ["python3", "tests/check-docs.py"])
    if go:
        run("gofmt", ["gofmt", "-l", "."], go_cpus)
        run("vet", ["go", "vet", "./..."], go_cpus)
        run("first-run", ["bash", "tests/first-run.sh", str(build)], go_cpus, needs=("go-build",))
        run("infra", ["bash", "tests/test-infra.sh", str(build)], go_cpus, needs=("go-build",))
        # vue-tsc is on the browser's critical path. Do not contend with it
        # using all race shards, but still run those tests if the build fails.
        if split:
            wait("web-build")
        run("go-race", ["bash", "tests/go-test.sh", "test-race"], go_cpus, JOBS=str(jobs))
    if web:
        run("e2e", ["bash", "web/scripts/e2e.sh", "--artifacts", str(build)], web_cpus,
            needs=("go-build", "web-build"), MOGU_E2E_SHOTS="0")
    while active:
        wait(next(iter(active)))
finally:
    # Each root owns its group. Give shell EXIT hooks time to stop children
    # in private groups before removing this invocation's shared outputs.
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
    shutil.rmtree(build)
    print(f"Total: {time.monotonic() - started:.1f}s; logs: {logs}")

raise SystemExit(128 + interrupted if interrupted else int(any(results.values())))
