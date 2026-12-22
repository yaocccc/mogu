"""Exercise verify.py with a sparse CPU mask and only inert gates on PATH."""

from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


RUNNER = Path(__file__).with_name("verify.py").resolve()
SPARSE = """
import os, runpy, sys
os.sched_getaffinity = lambda pid: set(range(3, 60, 3))
runpy.run_path(sys.argv[1], run_name="__main__")
"""
GATE = '''#!/bin/sh
[ -z "$MAKEFLAGS$PKG$RUN$RACE$BASE$E2E$PLAN$MOGU_E2E_JOBS" ] || exit 8
if [ "${0##*/}" = gofmt ]; then
  if [ -n "$GOFMT_OUT" ]; then printf '%s\\n' "$GOFMT_OUT"; fi
  exit 0
fi
echo "${0##*/} $* CPUs=$MOGU_CPUS JOBS=$JOBS"
if [ "${0##*/} $*" = "npm --prefix web test" ]; then exit "$WEB_EXIT"; fi
'''


class VerifyTest(unittest.TestCase):
    def check(self, budget, go_race, e2e, *, taskset=True, web_exit=0, gofmt_out=""):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ["gofmt", "go", "python3", "bash", "npm"] + (["taskset"] if taskset else []):
                gate = root / name
                gate.write_text(GATE)
                gate.chmod(0o700)
            env = dict(
                PATH=directory, TMPDIR=directory, MOGU_CPUS=str(budget),
                WEB_EXIT=str(web_exit), GOFMT_OUT=gofmt_out,
                MAKEFLAGS="RUN=Never", PKG="./none", RUN="Never",
                RACE="0", BASE="main", E2E="0", PLAN="1", JOBS="9", MOGU_E2E_JOBS="8",
            )
            result = subprocess.run([sys.executable, "-I", "-c", SPARSE, RUNNER], cwd=root, env=env,
                                    capture_output=True, text=True, timeout=10)
            want_fail = int(bool(web_exit or gofmt_out))
            self.assertEqual(result.returncode, want_fail, result.stderr or result.stdout)
            logs, = root.glob("mogu-verify-*")
            self.assertEqual({p.stem: int(p.read_text()) for p in logs.glob("*.exit")}, {
                "gofmt": 1 if gofmt_out else 0,
                "vet": 0,
                "docs": 0,
                "infra": 0,
                "web": web_exit,
                "web-build": 0,
                "first-run": 0,
                "e2e": 0,
                "go-race": 0,
            })
            self.assertEqual({p.stem: p.read_text().strip() for p in logs.glob("*.log")}, {
                "gofmt": gofmt_out,
                "vet": f"go vet ./... CPUs={budget} JOBS=",
                "docs": f"python3 tests/check-docs.py CPUs={budget} JOBS=",
                "infra": f"bash tests/test-infra.sh CPUs={budget} JOBS=",
                "web": f"npm --prefix web test CPUs={budget} JOBS=",
                "web-build": f"npm --prefix web run build CPUs={budget} JOBS=",
                "first-run": f"bash tests/first-run.sh CPUs={budget} JOBS=",
                "e2e": e2e,
                "go-race": go_race,
            })
            return result.stdout

    def test_sparse_split(self):
        self.check(
            8,
            "taskset -c 3,6,9,12,15 bash tests/go-test.sh test-race CPUs=5 JOBS=3",
            "taskset -c 18,21,24 npm --prefix web run e2e CPUs=3 JOBS=",
        )
        self.check(
            15,
            "taskset -c 3,6,9,12,15,18,21,24,27,30 bash tests/go-test.sh test-race CPUs=10 JOBS=7",
            "taskset -c 33,36,39,42,45 npm --prefix web run e2e CPUs=5 JOBS=",
        )

    def test_serial_after_web_failure(self):
        for budget, taskset, jobs in [(2, True, 1), (4, False, 3)]:
            with self.subTest(budget=budget, taskset=taskset):
                output = self.check(
                    budget,
                    f"bash tests/go-test.sh test-race CPUs={budget} JOBS={jobs}",
                    "npm --prefix web run e2e CPUs=2 JOBS=",
                    taskset=taskset,
                    web_exit=9,
                )
                events = [line.split()[:2] for line in output.splitlines() if line.startswith(("e2e:", "go-race:"))]
                self.assertEqual(events, [["e2e:", "starting"], ["e2e:", "exit"],
                                          ["go-race:", "starting"], ["go-race:", "exit"]])

    def test_gofmt_failure_recorded(self):
        self.check(
            4,
            "bash tests/go-test.sh test-race CPUs=4 JOBS=3",
            "npm --prefix web run e2e CPUs=2 JOBS=",
            taskset=False,
            gofmt_out="internal/daemon/foo.go",
        )


if __name__ == "__main__":
    unittest.main()
