#!/usr/bin/env bash
# make test [PKG=./internal/daemon] [RUN=Compact] or make test-race [JOBS=1]
set -euo pipefail
cd "$(dirname "$0")/.."

# Each process gets fresh locks, state and fake backends. e2e-env clears
# exported variables, so pass all Go arguments before entering the sandbox.
run_go() (
	. tests/e2e-env.sh || exit 1
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]] || exit 1
	trap 'rm -rf -- "$MOGU_E2E"' EXIT
	GORACE=atexit_sleep_ms=0 go "$@"
)

flags=(-count=1)
case ${1:-test} in
	test) ;;
	test-race) flags+=(-race -timeout=600s) ;;
	*) echo "expected test or test-race" >&2; exit 2 ;;
esac
jobs=${JOBS:-4}
[[ $jobs =~ ^([1-9]|[12][0-9]|3[0-2])$ ]] || { echo 'JOBS must be 1..32' >&2; exit 2; }
[[ ${PKG:-} != -* ]] || { echo 'PKG must be a package pattern' >&2; exit 2; }
if [[ -n ${PKG:-} || -n ${RUN:-} || $jobs == 1 ]]; then
	run_go test "${flags[@]}" -run="${RUN:-}" "${PKG:-./...}"
	exit
fi

# Shard only the slow daemon package. Keep its subpackages in the regular
# Go package scheduler, and let Go discover exactly the tests for this build.
daemon=$(run_go list ./internal/daemon)
packages=$(run_go list ./...)
others=()
while read -r pkg; do
	[[ $pkg == "$daemon" ]] || others+=("$pkg")
done <<<"$packages"

list=$(run_go test "${flags[@]}" -list='^(Test|Fuzz|Example)' "$daemon") || {
	printf '%s\n' "$list" >&2
	exit 1
}
patterns=()
count=0
while read -r name; do
	[[ $name =~ ^(Test|Fuzz|Example) ]] || continue
	i=$((count % jobs))
	patterns[i]+=${patterns[i]:+|}$name
	((count += 1))
done <<<"$list"
((count > 0)) || { echo 'No daemon tests discovered' >&2; exit 1; }

echo "internal/daemon: $count top-level tests in ${#patterns[@]} shards"
run_go test "${flags[@]}" "${others[@]}" &
pids=($!)
for pattern in "${patterns[@]}"; do
	run_go test "${flags[@]}" -run="^($pattern)$" "$daemon" &
	pids+=($!)
done

# Wait for every sandbox to finish even when an earlier job fails.
status=0
for pid in "${pids[@]}"; do
	wait "$pid" || status=$?
done
exit "$status"
