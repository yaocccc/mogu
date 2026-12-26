"""Exercise verify.py DAG ordering, prebuilt artifact handoff, serial fallback, and signal cleanup."""

from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest


RUNNER = Path(__file__).with_name("verify.py").resolve()
GATE = '''#!/bin/sh
[ -z "$MAKEFLAGS$PKG$RUN$RACE$BASE$E2E$PLAN$NOCACHE$MOGU_TEST_CACHE" ] || exit 8
name="${0##*/}"
if [ "$name" = gofmt ]; then
  if [ -n "$GOFMT_OUT" ]; then printf '%s\\n' "$GOFMT_OUT"; fi
  exit 0
fi
if [ "$name" = nice ]; then
  # nice -n 2 <cmd...>
  shift 2
  exec "$@"
fi
if [ "$1" = -euo ] && [ "$2" = pipefail ] && [ "$3" = -c ]; then
  label="$5"
  echo "$name $label CPUs=$MOGU_CPUS VITE_CACHE=${MOGU_VITE_CACHE_DIR:+set}"
  exit 0
fi
echo "$name $* CPUs=$MOGU_CPUS JOBS=$JOBS VET=$MOGU_GO_VET E2E_JOBS=$MOGU_E2E_JOBS MOGUD=${MOGU_PREBUILT_MOGUD:+set} MOGU=${MOGU_PREBUILT_MOGU:+set} PROBE=${MOGU_PREBUILT_PROBE:+set} DIST=${MOGU_PREBUILT_WEB_DIST:+set} RPC=${MOGU_PREBUILT_RPC_DIST:+set}"
if [ "$name $*" = "npm --prefix web test" ]; then exit "$WEB_EXIT"; fi
if [ -n "$HOLD_GATE" ] && [ "$name $*" = "$HOLD_GATE" ]; then
  if [ -n "$HOLD_READY" ]; then : > "$HOLD_READY"; fi
  sleep 30
fi
'''


class VerifyTest(unittest.TestCase):
    def make_stubs(self, root: Path, *, with_nice: bool = True) -> None:
        names = ["gofmt", "go", "python3", "bash", "npm"] + (["nice"] if with_nice else [])
        for name in names:
            gate = root / name
            gate.write_text(GATE)
            gate.chmod(0o700)

    def run_verify(
        self,
        budget: int,
        *,
        with_nice: bool = True,
        web_exit: int = 0,
        gofmt_out: str = "",
    ):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.make_stubs(root, with_nice=with_nice)
            env = dict(
                PATH=directory, TMPDIR=directory, MOGU_CPUS=str(budget),
                WEB_EXIT=str(web_exit), GOFMT_OUT=gofmt_out,
                HOLD_GATE="", HOLD_READY="",
                MAKEFLAGS="RUN=Never", PKG="./none", RUN="Never",
                RACE="0", BASE="main", E2E="0", PLAN="1", NOCACHE="1",
                JOBS="9", MOGU_E2E_JOBS="8", MOGU_TEST_CACHE="1",
                MOGU_PREBUILT_MOGUD="/stale", MOGU_PREBUILT_WEB_DIST="/stale",
            )
            result = subprocess.run(
                [sys.executable, "-I", str(RUNNER)],
                cwd=root, env=env, capture_output=True, text=True, timeout=10,
            )
            want_fail = int(bool(web_exit or gofmt_out))
            self.assertEqual(result.returncode, want_fail, result.stderr or result.stdout)
            logs, = root.glob("mogu-verify-*")
            # Artifacts dir is cleaned up after verification completes.
            self.assertFalse((logs / "artifacts").exists())
            exits = {p.stem: int(p.read_text()) for p in logs.glob("*.exit")}
            contents = {p.stem: p.read_text().strip() for p in logs.glob("*.log")}
            return result.stdout, exits, contents

    def test_parallel_dag_and_prebuilt_handoff(self):
        for budget, go_jobs, e2e_jobs, web_cpus in [(8, 4, 6, 4), (12, 6, 6, 6), (16, 6, 6, 8)]:
            with self.subTest(budget=budget):
                output, exits, contents = self.run_verify(budget)
                self.assertEqual(exits, {
                    "gofmt": 0, "docs": 0, "vet": 0, "build-bins": 0,
                    "infra": 0, "first-run": 0, "web-unit": 0, "web-tsc": 0,
                    "web-dist": 0, "e2e": 0, "go-race": 0,
                })
                self.assertEqual(contents["build-bins"], f"bash build-bins CPUs={budget} VITE_CACHE=")
                self.assertEqual(contents["web-dist"], f"bash web-dist CPUs={budget} VITE_CACHE=set")
                self.assertEqual(
                    contents["web-unit"],
                    f"npm --prefix web test CPUs={web_cpus} JOBS= VET= E2E_JOBS= MOGUD= MOGU= PROBE= DIST= RPC=",
                )
                self.assertEqual(
                    contents["infra"],
                    f"bash tests/test-infra.sh CPUs={budget} JOBS= VET= E2E_JOBS= MOGUD=set MOGU= PROBE= DIST= RPC=",
                )
                self.assertEqual(
                    contents["first-run"],
                    f"bash tests/first-run.sh CPUs={budget} JOBS= VET= E2E_JOBS= MOGUD=set MOGU=set PROBE=set DIST= RPC=",
                )
                self.assertEqual(
                    contents["e2e"],
                    f"npm --prefix web run e2e CPUs={budget} JOBS= VET= E2E_JOBS={e2e_jobs} MOGUD=set MOGU= PROBE= DIST=set RPC=set",
                )
                self.assertEqual(
                    contents["go-race"],
                    f"bash tests/go-test.sh test-race CPUs={budget} JOBS={go_jobs} VET=off E2E_JOBS= MOGUD= MOGU= PROBE= DIST= RPC=",
                )
                # Stage 1 pre-gates finish before Stage 2 go-race; Stage 3 e2e starts after go-race.
                lines = output.splitlines()
                go_start = next(i for i, l in enumerate(lines) if l.startswith("go-race: starting"))
                go_exit = next(i for i, l in enumerate(lines) if l.startswith("go-race: exit"))
                e2e_start = next(i for i, l in enumerate(lines) if l.startswith("e2e: starting"))
                bins_exit = next(i for i, l in enumerate(lines) if l.startswith("build-bins: exit"))
                dist_exit = next(i for i, l in enumerate(lines) if l.startswith("web-dist: exit"))
                infra_start = next(i for i, l in enumerate(lines) if l.startswith("infra: starting"))
                infra_exit = next(i for i, l in enumerate(lines) if l.startswith("infra: exit"))
                self.assertGreater(infra_start, bins_exit)
                self.assertGreater(go_start, max(bins_exit, dist_exit, infra_exit))
                self.assertGreater(e2e_start, go_exit)

    def test_serial_fallback_and_web_failure(self):
        output, exits, contents = self.run_verify(2, web_exit=9)
        self.assertEqual(exits["web-unit"], 9)
        self.assertEqual(exits["e2e"], 0)
        self.assertEqual(exits["go-race"], 0)
        self.assertEqual(
            contents["go-race"],
            "bash tests/go-test.sh test-race CPUs=2 JOBS=2 VET=off E2E_JOBS= MOGUD= MOGU= PROBE= DIST= RPC=",
        )
        self.assertEqual(
            contents["e2e"],
            "npm --prefix web run e2e CPUs=2 JOBS= VET= E2E_JOBS=2 MOGUD=set MOGU= PROBE= DIST=set RPC=set",
        )
        events = [l.split()[:2] for l in output.splitlines() if l.startswith(("e2e:", "go-race:"))]
        self.assertEqual(events, [["e2e:", "starting"], ["e2e:", "exit"], ["go-race:", "starting"], ["go-race:", "exit"]])

    def test_gofmt_failure_recorded(self):
        _, exits, contents = self.run_verify(4, with_nice=False, gofmt_out="internal/daemon/foo.go")
        self.assertEqual(exits["gofmt"], 1)
        self.assertEqual(contents["gofmt"], "internal/daemon/foo.go")

    def test_sigterm_stops_active_children_fast(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.make_stubs(root)
            ready = root / "ready"
            env = dict(
                PATH=directory + ":/bin:/usr/bin", TMPDIR=directory, MOGU_CPUS="4",
                WEB_EXIT="0", GOFMT_OUT="",
                HOLD_GATE="go vet ./...", HOLD_READY=str(ready),
            )
            begin = time.monotonic()
            proc = subprocess.Popen(
                [sys.executable, "-I", str(RUNNER)],
                cwd=root, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
            )
            deadline = time.monotonic() + 5.0
            while not ready.exists() and time.monotonic() < deadline:
                time.sleep(0.01)
            self.assertTrue(ready.exists(), "stubbed vet never started")
            proc.send_signal(signal.SIGTERM)
            out, _ = proc.communicate(timeout=5)
            elapsed = time.monotonic() - begin
            self.assertEqual(proc.returncode, 128 + signal.SIGTERM, out)
            self.assertLess(elapsed, 2.0, f"SIGTERM cleanup took too long: {elapsed:.2f}s")


if __name__ == "__main__":
    unittest.main()
