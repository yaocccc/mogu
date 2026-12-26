#!/usr/bin/env bash
# Run all test-infrastructure self-tests without invoking the gates they schedule.
set -euo pipefail
cd -P "$(dirname "$0")/.."

prebuilt_mogud=${MOGU_PREBUILT_MOGUD:-}
if [[ -n $prebuilt_mogud && -f $prebuilt_mogud && -x $prebuilt_mogud ]]; then
	mkdir -p bin
	tmp=$(mktemp bin/.mogud.XXXXXX)
	cp "$prebuilt_mogud" "$tmp"
	chmod 755 "$tmp"
	mv -fT "$tmp" bin/mogud
else
	bash tests/local-cpu.sh go build -o bin/ ./cmd/mogud
fi

for script in tests/go-test.sh tests/local-cpu.sh tests/test-stress.sh tests/first-run.sh tests/test-changed.sh web/scripts/e2e.sh web/scripts/e2e-schedule.sh; do
	bash -n "$script"
done
printf 'TestAlpha\nTestBeta\nTestGamma\n' | python3 -B -I tests/test-shards.py 2 /nonexistent >/dev/null
printf 'TestAlpha\nTestBeta\nTestGamma\n' | python3 -B -I tests/test-shards.py --with-loads 2 /nonexistent >/dev/null

# Pre-warm GOCACHE/GOMODCACHE once so parallel self-tests avoid redundant go env forks.
if [[ ${GOCACHE:-} != /* || ${GOMODCACHE:-} != /* ]]; then
	_go_env=$(go env GOCACHE GOMODCACHE)
	{
		IFS= read -r GOCACHE
		IFS= read -r GOMODCACHE
	} <<<"$_go_env"
	export GOCACHE GOMODCACHE
fi

work=$(mktemp -d /tmp/mogu-infra.XXXXXX)
pids=()
names=()
logs=()
cleanup() {
	local pid
	trap '' INT TERM
	for pid in "${pids[@]}"; do kill -TERM "$pid" 2>/dev/null || :; done
	wait 2>/dev/null || :
	rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

run_check() {
	local name=$1
	shift
	local log="$work/$name.log"
	names+=("$name")
	logs+=("$log")
	"$@" >"$log" 2>&1 &
	pids+=("$!")
}

run_check test-plan bash tests/local-cpu.sh python3 -B -I tests/test-plan-test.py
run_check test-changed bash tests/local-cpu.sh bash tests/test-changed-test.sh
run_check verify bash tests/local-cpu.sh python3 -B -I tests/verify-test.py
run_check e2e-schedule bash tests/local-cpu.sh bash tests/e2e-schedule-test.sh
run_check e2e-env bash tests/local-cpu.sh bash tests/e2e-env-test.sh
if [[ -f tests/internal/goimpact/main_test.go ]]; then
	run_check goimpact bash tests/local-cpu.sh go test -count=1 ./tests/internal/goimpact
fi

status=0
for i in "${!pids[@]}"; do
	rc=0
	wait "${pids[i]}" || rc=$?
	if (( rc != 0 )); then
		echo "Infra self-test FAILED (${names[i]}, exit $rc):" >&2
		cat "${logs[i]}" >&2
		status=$rc
	fi
done
pids=()
if (( status == 0 )); then
	echo 'Test infrastructure checks passed.'
fi
exit "$status"
