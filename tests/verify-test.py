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
[ -z "$MAKEFLAGS$PKG$RUN$MOGU_E2E_JOBS" ] || exit 8
echo "${0##*/} $* CPUs=$MOGU_CPUS JOBS=$JOBS"
if [ "$*" = "--prefix web test" ]; then exit "$WEB_EXIT"; fi
'''


class VerifyTest(unittest.TestCase):
    def check(self, budget, make, e2e, *, taskset=True, web_exit=0):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ["python3", "npm", "make"] + (["taskset"] if taskset else []):
                gate = root / name
                gate.write_text(GATE)
                gate.chmod(0o700)
            env = dict(PATH=directory, TMPDIR=directory, MOGU_CPUS=str(budget), WEB_EXIT=str(web_exit),
                       MAKEFLAGS="RUN=Never", PKG="./none", RUN="Never", JOBS="9", MOGU_E2E_JOBS="8")
            result = subprocess.run([sys.executable, "-I", "-c", SPARSE, RUNNER], cwd=root, env=env,
                                    capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, int(bool(web_exit)), result.stderr or result.stdout)
            logs, = root.glob("mogu-verify-*")
            self.assertEqual({p.stem: int(p.read_text()) for p in logs.glob("*.exit")},
                             {"docs": 0, "web": web_exit, "web-build": 0, "e2e": 0, "test-race": 0})
            self.assertEqual({p.stem: p.read_text().strip() for p in logs.glob("*.log")}, {
                "docs": f"python3 tests/check-docs.py CPUs={budget} JOBS=",
                "web": f"npm --prefix web test CPUs={budget} JOBS=",
                "web-build": f"npm --prefix web run build CPUs={budget} JOBS=",
                "e2e": e2e,
                "test-race": make.format("test-race")})
            return result.stdout

    def test_sparse_split(self):
        self.check(8, "taskset -c 3,6,9,12,15 make {} CPUs=5 JOBS=3",
                   "taskset -c 18,21,24 npm --prefix web run e2e CPUs=3 JOBS=")
        self.check(15, "taskset -c 3,6,9,12,15,18,21,24,27,30 make {} CPUs=10 JOBS=7",
                   "taskset -c 33,36,39,42,45 npm --prefix web run e2e CPUs=5 JOBS=")

    def test_serial_after_web_failure(self):
        for budget, taskset, jobs in [(2, True, 1), (4, False, 3)]:
            with self.subTest(budget=budget, taskset=taskset):
                output = self.check(budget, f"make {{}} CPUs={budget} JOBS={jobs}",
                                    "npm --prefix web run e2e CPUs=2 JOBS=", taskset=taskset, web_exit=9)
                events = [line.split()[:2] for line in output.splitlines() if line.startswith(("e2e:", "test-race:"))]
                self.assertEqual(events, [["e2e:", "starting"], ["e2e:", "exit"],
                                          ["test-race:", "starting"], ["test-race:", "exit"]])


if __name__ == "__main__":
    unittest.main()
