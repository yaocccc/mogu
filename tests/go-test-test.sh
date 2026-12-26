#!/usr/bin/env bash
# Exercise the real binary/list/shard path on a tiny private module. RUN avoids
# publishing fixture timings into the developer's real daemon timing hints.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
[[ $HOME == /tmp/mogu-e2e.??????/home ]]
cd "$HOME"
mkdir -p tests internal/daemon other
cp "$MOGU_SRC"/tests/{go-test.sh,e2e-env.sh,test-shards.py} tests/
printf 'module fixture\n\ngo 1.23\n' >go.mod
cat >internal/daemon/shard_test.go <<'EOF'
package daemon

import ("os"; "testing")

func record(t *testing.T) {
    if os.Getenv("MOGU_E2E")+"/home" != os.Getenv("HOME") { t.Fatal("missing sandbox") }
    if os.TempDir() != os.Getenv("MOGU_E2E") { t.Fatal("temporary state escapes sandbox") }
    f, err := os.OpenFile("../../seen", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
    if err != nil { t.Fatal(err) }
    defer f.Close()
    if _, err = f.WriteString(t.Name()+" "+os.Getenv("HOME")+"\n"); err != nil { t.Fatal(err) }
}
func TestA(t *testing.T) { record(t) }
func TestAB(t *testing.T) { record(t); t.Fatal("intentional shard failure") }
func TestB(t *testing.T) { record(t) }
EOF
printf 'package other\nimport "testing"\nfunc TestOther(t *testing.T) {}\n' >other/other_test.go

# Hold both jobs in a full run. Only the harness owns the write end of fd 8's
# pipe: even a runner stuck in a foreground wait can unwind on EOF in finally.
watchdog=false
if timeout --foreground --verbose -k 5s 1s true 2>/dev/null; then
	watchdog=true
	mkdir fake
	cat >fake/go <<'EOF'
#!/usr/bin/env bash
case $1 in
	env) printf '%s\n' "${!2}"; exit ;;
	list) printf '%s\n' "$PWD/internal/daemon" "$PWD/other"; exit ;;
	test) ;;
	*) exit 2 ;;
esac
job=run; work=-; status=17
while (( $# )); do
	case $1 in
		-o) job=compile; work=$2; status=42; break ;;
		./other) job=sibling ;;
	esac
	shift
done
# A successful empty hot-package build must not mask a sibling failure.
if [[ -e sibling-fails ]]; then
	if [[ $job == compile ]]; then
		printf '#!/bin/sh\nexit 0\n' >"$work/daemon.test"
		chmod +x "$work/daemon.test"
	elif [[ $job == sibling ]]; then
		exit 17
	fi
	exit 0
fi
printf '%s %s %s %s\n' "$job" "$MOGU_E2E" "$work" "$$"
read -r _ <&8
exit "$status"
EOF
	chmod +x fake/go
	PATH="$PWD/fake:$PATH" JOBS=2 python3 -I - <<'PY'
import os, select, signal, subprocess
from pathlib import Path

for interrupt in (True, False):
    cmd = ['bash', '-c', 'exec 8<&0; exec bash tests/go-test.sh test']
    p = subprocess.Popen(cmd, start_new_session=True, stdin=subprocess.PIPE,
                         stdout=subprocess.PIPE, stderr=open('cancel.log', 'w'), bufsize=0)
    roots = []
    try:
        jobs, groups = {}, {p.pid}
        for _ in range(2):
            assert select.select([p.stdout], [], [], 5)[0], 'jobs not ready'
            job, root, work, pid = p.stdout.readline().decode().split()
            groups.add(os.getpgid(int(pid)))
            jobs[job] = work
            roots.append(Path(root))
        assert jobs.keys() == {'compile', 'sibling'} and len(groups) == 3
        roots.append(Path(jobs['compile']))
        assert len(set(roots)) == 3 and all(root.is_dir() for root in roots)
        if interrupt:
            assert p.poll() is None and os.getpgid(p.pid) == p.pid
            os.killpg(p.pid, signal.SIGTERM)
        else:
            p.stdin.close()  # Both fail; the compile status must win.
        assert p.wait(timeout=2) == (143 if interrupt else 42), p.returncode
        # All workers inherit stdout. Even a stopped survivor prevents EOF.
        assert select.select([p.stdout], [], [], 0)[0] and not p.stdout.read(1), 'worker survived'
    finally:
        p.stdin.close()
        p.wait(timeout=5)
        assert select.select([p.stdout], [], [], 5)[0] and not p.stdout.read(1)
        assert not any(root.exists() for root in roots), roots
PY
	status=0
	touch sibling-fails
	PATH="$PWD/fake:$PATH" JOBS=2 RUN=Test PKG=./... bash tests/go-test.sh test || status=$?
	if [[ $status != 17 ]]; then
		echo "Expected sibling failure 17 after successful build, got $status" >&2
		exit 1
	fi
fi

PLAN=1 RACE=1 RUN='^TestA$' PKG=./internal/daemon bash tests/go-test.sh auto >run.log
[[ ! -e seen ]]
grep -Fq -- '-race' run.log
grep -Fq -- '^TestA$' run.log
if JOBS=2 RUN=Test PKG=./... bash tests/go-test.sh auto >run.log 2>&1; then
	echo 'Failed shard returned success' >&2
	exit 1
fi
grep -q 'intentional shard failure' run.log
grep -q 'fixture/other' run.log
diff -u <(printf '%s\n' TestA TestAB TestB) <(cut -d' ' -f1 seen | sort)
if $watchdog; then
	[[ $(cut -d' ' -f2 seen | sort -u | wc -l) == 2 ]]
fi
while read -r _ home; do [[ $home != "$HOME" && ! -e $home ]]; done <seen

# Observe which tests ran, not the internal schedule or diagnostic format.
check_focus() {
	local want=$1 names=$2 status=0
	shift 2
	: >seen
	JOBS=${JOBS:-2} bash tests/go-test.sh test --focus ./internal/daemon "$@" >run.log 2>&1 || status=$?
	if [[ $want == fail ]]; then
		(( status != 0 ))
		grep -q 'intentional shard failure' run.log
	else
		(( status == 0 ))
	fi
	diff -u <(printf '%s\n' "$names") <(cut -d' ' -f1 seen | sort | paste -sd' ')
}
check_focus pass TestA TestA
check_focus fail TestAB TestAB
JOBS=1 check_focus pass 'TestA TestB' TestA TestB
# Even a partially stale selection must widen before executing any tests.
check_focus fail 'TestA TestAB TestB' TestMissing
check_focus fail 'TestA TestAB TestB' TestB TestMissing

# Exercise the Make filter quoting and Go's actual subtest selection together.
mkdir -p web/{src,public,tests}
cp "$MOGU_SRC/Makefile" .
cp "$MOGU_SRC"/tests/{local-cpu.sh,test-stress.sh} tests/
printf 'func TestParent(t *testing.T) { t.Run("child", record) }\n' >>internal/daemon/shard_test.go
: >seen
make test-stress PKG=./... RUN='^TestParent$/^ch[io]ld$' REPEAT=2
diff -u <(printf '%s\n' TestParent/child TestParent/child) <(cut -d' ' -f1 seen)
: >seen
if make test-stress PKG=./internal/daemon RUN='^TestAB$' REPEAT=1 >run.log 2>&1; then
	echo 'Failed stress test returned success' >&2
	exit 1
fi
grep -q 'intentional shard failure' run.log
diff -u <(echo TestAB) <(cut -d' ' -f1 seen)
for run in '^TestMissing$' '^TestParent$/^missing$'; do
	if make test-stress PKG=./... RUN="$run" REPEAT=2 >run.log 2>&1; then
		echo "Empty stress selection returned success: $run" >&2
		exit 1
	fi
	grep -F "No stress tests matched PKG=./... RUN=$run" run.log
done
