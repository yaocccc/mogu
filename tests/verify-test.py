"""Exercise verify.py with a sparse affinity mask and inert gates on PATH."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


RUNNER = Path(__file__).with_name("verify.py").resolve()
SPARSE = """
import os, runpy, sys
os.sched_getaffinity = lambda pid: set(range(3, 60, 3))
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
"""
GATE = '''#!/bin/sh
[ -z "$MAKEFLAGS$PKG$RUN$RACE$BASE$E2E$PLAN$MOGU_E2E_JOBS$MOGU_STRESS" ] || exit 8
cmd="${0##*/} $*"
if [ "${0##*/}" = gofmt ]; then
  if [ -n "$GOFMT_OUT" ]; then printf '%s\\n' "$GOFMT_OUT"; fi
  exit 0
fi
echo "$cmd CPUs=$MOGU_CPUS JOBS=$JOBS"
case "$cmd" in
  'go build '*) [ "$FAIL" != go-build ] || exit 6; : > go-ready ;;
  'npm --prefix web run build '*) [ "$FAIL" != web-build ] || exit 7; : > web-ready ;;
  'npm --prefix web test') [ "$FAIL" != web ] || exit 9 ;;
  'bash web/scripts/e2e.sh '*) [ -e go-ready ] && [ -e web-ready ] || exit 10 ;;
  'bash tests/first-run.sh '*|'bash tests/test-infra.sh '*) [ -e go-ready ] || exit 11 ;;
esac
'''


class VerifyTest(unittest.TestCase):
    def check(self, budget, *, taskset=True, fail="", gofmt_out="", only=None):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ["gofmt", "go", "python3", "bash", "npm"] + (["taskset"] if taskset else []):
                gate = root / name
                gate.write_text(GATE)
                gate.chmod(0o700)
            env = dict(
                PATH=directory, TMPDIR=directory, MOGU_CPUS=str(budget), FAIL=fail, GOFMT_OUT=gofmt_out,
                MAKEFLAGS="RUN=Never", PKG="./none", RUN="Never", RACE="0", BASE="main", E2E="0",
                PLAN="1", JOBS="9", MOGU_E2E_JOBS="8", MOGU_STRESS="1",
            )
            args = [sys.executable, "-I", "-c", SPARSE, RUNNER]
            if only:
                args.extend(["--only", only])
            result = subprocess.run(args, cwd=root, env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, int(bool(fail or gofmt_out)), result.stderr or result.stdout)
            logs, = root.glob("mogu-verify-*")
            output = {p.stem: p.read_text().strip() for p in logs.glob("*.log")}
            expected = {"go-build": 0}
            if only != "web":
                expected.update(dict(gofmt=int(bool(gofmt_out)), vet=0, infra=0))
                expected.update({"go-race": 0, "first-run": 0})
            if only != "go":
                expected.update({"web": 0, "web-build": 0, "e2e": 0})
            if not only:
                expected["docs"] = 0
            if fail:
                expected[fail] = {"web": 9, "go-build": 6, "web-build": 7}[fail]
            if fail == "go-build":
                expected.update({"first-run": 125, "infra": 125, "e2e": 125})
            if fail == "web-build":
                expected["e2e"] = 125
            self.assertEqual({p.stem: int(p.read_text()) for p in logs.glob("*.exit")}, expected, output)
            self.assertEqual(set(output), set(expected))
            artifacts = logs / "build"
            self.assertFalse(artifacts.exists())
            commands = {
                "vet": "go vet ./...",
                "docs": "python3 tests/check-docs.py",
                "go-build": f"go build -o {artifacts}/ ./cmd/mogud" + (" ./cmd/mogu" if only != "web" else ""),
                "first-run": f"bash tests/first-run.sh {artifacts}",
                "infra": f"bash tests/test-infra.sh {artifacts}",
                "web": "npm --prefix web test",
                "web-build": f"npm --prefix web run build -- --outDir {artifacts}/dist --emptyOutDir",
                "e2e": f"bash web/scripts/e2e.sh --artifacts {artifacts}",
                "go-race": "bash tests/go-test.sh test-race",
            }
            for name, code in expected.items():
                if name == "gofmt":
                    self.assertEqual(output[name], gofmt_out)
                elif code == 125:
                    self.assertIn("blocked", output[name])
                else:
                    self.assertEqual(output[name].split(" CPUs=")[0], commands[name])
            return output, result.stdout

    @unittest.skipUnless(hasattr(os, "sched_getaffinity") and shutil.which("taskset"), "Linux affinity")
    def test_local_cpu_limits_and_priority(self):
        allowed = sorted(os.sched_getaffinity(0))
        priority = os.getpriority(os.PRIO_PROCESS, 0)
        env = {k: v for k, v in os.environ.items() if k not in ("MOGU_CPUS", "_MOGU_LOCAL_CPUS")}
        probe = "import os; print(os.environ['MOGU_CPUS'], os.nice(0), *sorted(os.sched_getaffinity(0)))"
        n = len(allowed)
        interactive = (n + 1) // 2
        full = n - (n + 7) // 8 if n > 2 else interactive
        for args, count, delta in (([], interactive, 10), (["--verify"], full, 5)):
            output = subprocess.check_output(["bash", RUNNER.with_name("local-cpu.sh"), *args,
                                              sys.executable, "-I", "-c", probe], text=True, env=env)
            self.assertEqual(list(map(int, output.split())), [count, min(priority + delta, 19), *allowed[:count]])

    @unittest.skipUnless(hasattr(os, "sched_getaffinity") and shutil.which("taskset"), "Linux affinity")
    def test_balanced_local_budget(self):
        allowed = sorted(os.sched_getaffinity(0))
        env = {k: v for k, v in os.environ.items() if k not in (
            "MOGU_CPUS", "_MOGU_LOCAL_CPUS", "JOBS", "MOGU_E2E_JOBS")}

        def probe(**settings):
            code = ("import os; print(os.environ['MOGU_CPUS'], os.getenv('JOBS', '-'), "
                    "os.getenv('MOGU_E2E_JOBS', '-'), *sorted(os.sched_getaffinity(0)))")
            output = subprocess.check_output(["bash", RUNNER.with_name("local-cpu.sh"), "--balanced",
                                              sys.executable, "-I", "-c", code], text=True, env=dict(env, **settings))
            count, go, web, *mask = output.split()
            self.assertEqual(len(mask), int(count))
            self.assertTrue(set(map(int, mask)) <= set(allowed))
            return go, web, list(map(int, mask))

        n = len(allowed)
        _, _, selected = probe()
        self.assertEqual(len(selected), (n + 1) // 2)
        self.assertEqual(probe(MOGU_CPUS=str(n)), ("4" if n > 4 else "-", "2" if n > 2 else "-", allowed))
        self.assertEqual(probe(MOGU_CPUS="all"), ("-", "-", allowed))
        self.assertEqual(probe(JOBS="1", MOGU_E2E_JOBS="3"), ("1", "3", selected))

    def test_sparse_budget(self):
        # Children share the inherited sparse mask; no child widens it. The
        # lane budgets bound worker counts, not which cores may be borrowed.
        for budget, go, jobs, web in [(8, 5, 4, 3), (14, 8, 6, 6)]:
            logs, _ = self.check(budget)
            self.assertTrue(logs["go-race"].endswith(f" CPUs={go} JOBS={jobs}"))
            self.assertTrue(logs["e2e"].endswith(f" CPUs={web} JOBS="))

    def test_serial_after_web_failure(self):
        for budget, taskset in [(1, True), (2, True), (4, False)]:
            with self.subTest(budget=budget, taskset=taskset):
                logs, output = self.check(budget, taskset=taskset, fail="web")
                self.assertTrue(logs["e2e"].endswith(f" CPUs={budget} JOBS="))
                events = [line.split()[1] for line in output.splitlines() if line.split()[0].endswith(":")
                          and line.split()[1] in ("starting", "exit")]
                self.assertEqual(events, ["starting", "exit"] * len(logs))

    def test_small_runner_compiles_after_vitest(self):
        # A cold import in a timed unit test must not compete with both
        # compilers on a four-core runner. A failure still runs other checks.
        for only in (None, "web"):
            with self.subTest(only=only):
                _, output = self.check(4, fail="web", only=only)
                for gate in ("go-build", "web-build"):
                    self.assertLess(output.index("web: exit 9"), output.index(f"{gate}: starting"))

    def test_only_failed_prerequisites_block_consumers(self):
        self.check(8, fail="go-build")
        self.check(8, fail="web-build")
        self.check(8, gofmt_out="internal/daemon/foo.go")

    def test_ci_slices(self):
        for only in ("go", "web"):
            logs, _ = self.check(8, only=only)
            self.assertIn(" CPUs=8 ", logs["go-race" if only == "go" else "e2e"])


if __name__ == "__main__":
    unittest.main()
