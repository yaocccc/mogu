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
if timeout --foreground --verbose -k 5s 1s true 2>/dev/null; then
	grep -q '3 top-level tests in 2 shards' run.log
	[[ $(cut -d' ' -f2 seen | sort -u | wc -l) == 2 ]]
fi
while read -r _ home; do [[ $home != "$HOME" && ! -e $home ]]; done <seen

# Exact alternatives are anchored (TestA must not run TestAB). The selector
# checks the current binary; even a *partial* stale match must widen the run.
: >seen
JOBS=1 bash tests/go-test.sh test --focus ./internal/daemon TestA TestB >run.log 2>&1
diff -u <(printf '%s\n' TestA TestB) <(cut -d' ' -f1 seen | sort)
for names in 'Missing' 'TestB Missing'; do
	: >seen
	if JOBS=2 bash tests/go-test.sh test --focus ./internal/daemon $names >run.log 2>&1; then
		echo 'Unmatched selection missed the failing test' >&2
		exit 1
	fi
	grep -q 'whole package' run.log
	grep -q 'intentional shard failure' run.log
	diff -u <(printf '%s\n' TestA TestAB TestB) <(cut -d' ' -f1 seen | sort)
done
