"""Run the full verification gates inside the CPU budget chosen by local-cpu.sh."""

import os
from pathlib import Path
import shutil
import signal
import subprocess
import tempfile
import time


# Command-line make variables and incremental hints must not leak into verify.
for key in (
    "MAKEFLAGS", "MFLAGS", "GNUMAKEFLAGS", "MAKEOVERRIDES", "MAKEFILES",
    "PKG", "RUN", "JOBS", "RACE", "BASE", "E2E", "PLAN", "NOCACHE",
    "MOGU_E2E_JOBS", "MOGU_TEST_CACHE", "MOGU_GO_VET",
    "MOGU_PREBUILT_MOGUD", "MOGU_PREBUILT_MOGU", "MOGU_PREBUILT_PROBE",
    "MOGU_PREBUILT_WEB_DIST", "MOGU_PREBUILT_RPC_DIST", "MOGU_VITE_CACHE_DIR",
):
    os.environ.pop(key, None)

budget = int(os.environ.get("MOGU_CPUS") or os.cpu_count() or 1)
parallel = budget > 2
# Three-stage zero-oversubscription schedule on the caller's CPU budget:
# Stage 1 runs all fast gates & shared builds (gofmt, docs, vet, build-bins ->
# infra + first-run, web-unit, web-tsc, web-dist) in ~5s with full CPU.
# Stage 2 runs full-budget go-race alone (exact 1:1 thread-to-core fit) so
# parallelized Go -race suites never starve 100ms Lua budgets or thrash caches.
# Stage 3 runs browser E2E alone with prebuilt binaries/bundles so Chromium
# frame-rate and burst tests never fight Go -race for CPU.
e2e_jobs = min(6, max(2, (budget * 3 + 3) // 4)) if parallel else 2
go_jobs = max(1, min(6, (budget + 1) // 2)) if parallel else max(1, min(2, budget))
web_unit_cpus = min(budget, max(2, budget // 2)) if parallel else budget

logs = Path(tempfile.mkdtemp(prefix="mogu-verify-"))
artifacts = logs / "artifacts"
bin_dir = artifacts / "bin"
mogud_bin = bin_dir / "mogud"
mogu_bin = bin_dir / "mogu"
probe_bin = bin_dir / "probe"
web_dist = artifacts / "dist"
rpc_dist = artifacts / "rpc-dist"
vite_cache = artifacts / "vite-cache"

if not parallel:
    print("Insufficient CPUs for parallel verify; running all gates serially.")
print(
    f"Logs: {logs} (budget: {budget} CPUs; staged full-budget: "
    f"Go JOBS={go_jobs}, E2E JOBS={e2e_jobs})"
)

started = time.monotonic()
active = {}
exit_codes = {}
failed = False
interrupted = 0


def interrupt(signum, frame):
    # Don't raise between spawning a child and registering its process group.
    global interrupted
    interrupted = signum


for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, interrupt)


def finish(name, code, elapsed):
    global failed
    if name == "gofmt" and code == 0:
        try:
            if (logs / "gofmt.log").read_text().strip():
                code = 1
        except OSError:
            code = 1
    exit_codes[name] = code
    failed |= code != 0
    (logs / f"{name}.exit").write_text(f"{code}\n")
    print(f"{name}: exit {code} ({elapsed:.1f}s)")


def start(name, command, cpus=budget, **env):
    if interrupted:
        raise SystemExit(128 + interrupted)
    print(f"{name}: starting {' '.join(command)}")
    child_env = dict(os.environ, MOGU_CPUS=str(cpus), _MOGU_LOCAL_CPUS=str(cpus), **env)
    with (logs / f"{name}.log").open("w") as log:
        try:
            child = subprocess.Popen(
                command, env=child_env, stdout=log, stderr=subprocess.STDOUT,
                start_new_session=True,
            )
            active[name] = child, time.monotonic()
        except OSError as error:
            print(error, file=log)
            finish(name, 127, 0)


def poll_active():
    completed = []
    for key, (child, begin) in list(active.items()):
        if child.poll() is not None:
            del active[key]
            finish(key, child.returncode, time.monotonic() - begin)
            completed.append(key)
    return completed


def wait(name):
    while name in active:
        if interrupted:
            raise SystemExit(128 + interrupted)
        poll_active()
        if name in active:
            time.sleep(0.01)


BUILD_BINS_CMD = [
    "bash", "-euo", "pipefail", "-c",
    (
        'mkdir -p "$1" && '
        'go build -o "$1/" ./cmd/mogud ./cmd/mogu & p1=$!; '
        'go build -o "$1/probe" ./cmd/mogud/testdata/native-wire.go & p2=$!; '
        's=0; wait "$p1" || s=$?; wait "$p2" || s=$?; exit "$s"'
    ),
    "build-bins", str(bin_dir),
]

WEB_DIST_CMD = [
    "bash", "-euo", "pipefail", "-c",
    (
        'cd web; '
        'MOGU_SKIP_GIT_BUILD=1 MOGU_VITE_CACHE_DIR="$2/prod" '
        'node node_modules/vite/bin/vite.js build --outDir "$1" --emptyOutDir --logLevel warn & p1=$!; '
        'MOGU_SKIP_GIT_BUILD=1 MOGU_VITE_CACHE_DIR="$2/rpc" '
        'node --input-type=module -e '
        '\'import { rpcDist } from "./e2e/rpc.mjs"; await rpcDist(process.argv[1])\' "$1" & p2=$!; '
        's=0; wait "$p1" || s=$?; wait "$p2" || s=$?; exit "$s"'
    ),
    "web-dist", str(web_dist), str(vite_cache),
]

GO_RACE_CMD = ["bash", "tests/go-test.sh", "test-race"]


def prebuilt_bin_env():
    if exit_codes.get("build-bins") == 0:
        return {
            "MOGU_PREBUILT_MOGUD": str(mogud_bin),
            "MOGU_PREBUILT_MOGU": str(mogu_bin),
            "MOGU_PREBUILT_PROBE": str(probe_bin),
        }
    return {}


def prebuilt_e2e_env():
    env = {"MOGU_E2E_SHOTS": "0", "MOGU_E2E_JOBS": str(e2e_jobs)}
    if exit_codes.get("build-bins") == 0:
        env["MOGU_PREBUILT_MOGUD"] = str(mogud_bin)
    if exit_codes.get("web-dist") == 0:
        env["MOGU_PREBUILT_WEB_DIST"] = str(web_dist)
        env["MOGU_PREBUILT_RPC_DIST"] = str(rpc_dist)
    return env


try:
    if parallel:
        # Stage 1 (T=0): run all fast static, unit, infra, first-run, and build
        # gates in parallel (~5s total) without Go -race CPU contention.
        start("gofmt", ["gofmt", "-l", "."])
        start("docs", ["python3", "tests/check-docs.py"])
        start("vet", ["go", "vet", "./..."])
        start("build-bins", BUILD_BINS_CMD)
        start("web-unit", ["npm", "--prefix", "web", "test"], cpus=web_unit_cpus)
        start("web-tsc", ["npm", "--prefix", "web", "run", "typecheck"])
        start("web-dist", WEB_DIST_CMD, MOGU_VITE_CACHE_DIR=str(vite_cache))

        started_after_bins = False
        while active or not started_after_bins:
            if interrupted:
                raise SystemExit(128 + interrupted)
            poll_active()
            if not started_after_bins and "build-bins" in exit_codes:
                started_after_bins = True
                bin_env = prebuilt_bin_env()
                infra_env = {"MOGU_PREBUILT_MOGUD": bin_env["MOGU_PREBUILT_MOGUD"]} if bin_env else {}
                start("infra", ["bash", "tests/test-infra.sh"], **infra_env)
                start("first-run", ["bash", "tests/first-run.sh"], **bin_env)
            if active:
                time.sleep(0.01)

        # Stage 2: full-budget Go -race alone (vet already completed in Stage 1).
        start("go-race", GO_RACE_CMD, JOBS=str(go_jobs), MOGU_GO_VET="off")
        wait("go-race")

        # Stage 3: full-budget browser E2E alone, reusing prebuilt binaries & bundles.
        start("e2e", ["npm", "--prefix", "web", "run", "e2e"], **prebuilt_e2e_env())
        wait("e2e")
    else:
        for gate, cmd, extra_env in (
            ("gofmt", ["gofmt", "-l", "."], {}),
            ("docs", ["python3", "tests/check-docs.py"], {}),
            ("vet", ["go", "vet", "./..."], {}),
            ("build-bins", BUILD_BINS_CMD, {}),
        ):
            start(gate, cmd, **extra_env)
            wait(gate)
        bin_env = prebuilt_bin_env()
        infra_env = {"MOGU_PREBUILT_MOGUD": bin_env["MOGU_PREBUILT_MOGUD"]} if bin_env else {}
        for gate, cmd, extra_env in (
            ("infra", ["bash", "tests/test-infra.sh"], infra_env),
            ("first-run", ["bash", "tests/first-run.sh"], bin_env),
            ("web-unit", ["npm", "--prefix", "web", "test"], {}),
            ("web-tsc", ["npm", "--prefix", "web", "run", "typecheck"], {}),
            ("web-dist", WEB_DIST_CMD, {"MOGU_VITE_CACHE_DIR": str(vite_cache)}),
        ):
            start(gate, cmd, **extra_env)
            wait(gate)
        start("e2e", ["npm", "--prefix", "web", "run", "e2e"], **prebuilt_e2e_env())
        wait("e2e")
        start("go-race", GO_RACE_CMD, JOBS=str(go_jobs), MOGU_GO_VET="off")
        wait("go-race")
finally:
    # Signal whole groups, including npm/make children. Give sandbox traps time to run.
    if active:
        for child, _ in active.values():
            try:
                os.killpg(child.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
        deadline = time.monotonic() + 3.0
        while active and time.monotonic() < deadline:
            for key, (child, begin) in list(active.items()):
                if child.poll() is not None:
                    del active[key]
                    finish(key, child.returncode, time.monotonic() - begin)
            if active:
                time.sleep(0.05)
        for child, _ in active.values():
            try:
                os.killpg(child.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        for name, (child, begin) in list(active.items()):
            del active[name]
            finish(name, child.wait(), time.monotonic() - begin)
    shutil.rmtree(artifacts, ignore_errors=True)
    print(f"Total: {time.monotonic() - started:.1f}s; logs: {logs}")

raise SystemExit(128 + interrupted if interrupted else int(failed))
