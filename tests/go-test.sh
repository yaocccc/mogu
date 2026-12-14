#!/usr/bin/env bash
# make test [PKG=./internal/daemon] [RUN=Compact] or make test-race [JOBS=1]
set -euo pipefail
cd -P "$(dirname "$0")/.."

# Each process gets fresh locks, state and fake backends. e2e-env clears
# exported variables, so pass all arguments before entering the sandbox.
sandbox() (
	. tests/e2e-env.sh || exit 1
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]] || exit 1
	trap 'rm -rf -- "$MOGU_E2E"' EXIT
	export GORACE=atexit_sleep_ms=0
	"$@"
)

flags=(-count=1)
case ${1:-test} in
	test) ;;
	test-race) flags+=(-race -timeout=600s) ;;
	*) echo "expected test or test-race" >&2; exit 2 ;;
esac
if (( $# )); then shift; fi
jobs=${JOBS:-}
if [[ -z $jobs ]]; then
	cores=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN || echo 4)
	jobs=$(( (cores * 3 + 3) / 4 ))
	if (( jobs > 12 )); then jobs=12; fi
fi
[[ $jobs =~ ^([1-9]|[12][0-9]|3[0-2])$ ]] || { echo 'JOBS must be 1..32' >&2; exit 2; }

# test-changed supplies explicit package directories instead of PKG. Leave
# filters, arbitrary package patterns and unsharded runs entirely to Go.
if (( $# )); then
	for pkg; do
		[[ $pkg == ./* ]] || { echo 'expected relative package directories' >&2; exit 2; }
	done
elif [[ -n ${PKG:-} ]]; then
	[[ $PKG != -* ]] || { echo 'PKG must be a package pattern' >&2; exit 2; }
	set -- "$PKG"
fi
if [[ -n ${RUN:-} || $jobs == 1 ]]; then
	if (( ! $# )); then set -- ./...; fi
	sandbox go test "${flags[@]}" -run="${RUN:-}" "$@"
	exit
fi
if (( ! $# )); then
	dirs=$(sandbox go list -f '{{.Dir}}' ./...)
	while IFS= read -r dir; do set -- "$@" ".${dir#"$PWD"}"; done <<<"$dirs"
fi
hot=()
others=()
for pkg; do
	case $pkg in
		./internal/daemon|./internal/tui) hot+=("$pkg") ;;
		*) others+=("$pkg") ;;
	esac
done
if (( ! ${#hot[@]} )); then
	sandbox go test "${flags[@]}" "${others[@]}"
	exit
fi

list_tests() {
	cd "$1" && "$2" -test.list='^(Test|Fuzz|Example)'
}

run_shard() {
	local dir=$1 bin=$2 label=$3 pattern=$4 start=$SECONDS output
	cd "$dir"
	# Shards already run concurrently. Avoid a full CPU-sized runtime per
	# process, but keep multiple threads for concurrency and race checks.
	export GOMAXPROCS=2
	if output=$("$bin" -test.timeout=600s -test.run="^($pattern)$" 2>&1); then
		printf 'ok\t%s\t%ss\n' "$label" "$(( SECONDS - start ))"
	else
		printf '%s\nFAIL\t%s\n' "$output" "$label" >&2
		return 1
	fi
}

shard() {
	local pkg=$1 slots=$2 bin="$work/${1##*/}.test" list name i count=0
	local patterns=() names=() slow=()
	list=$(sandbox list_tests "$pkg" "$bin")
	# Isolate the real 9-10s timeout probes and the race-heavy layout sweep
	# when there are slots to spare. New tests join the round-robin pool.
	while read -r name; do
		[[ $name =~ ^(Test|Fuzz|Example) ]] || continue
		if [[ $slots -ge 6 && ( $name == TestCodexFirstSendModelCheck || $name == TestCodexFirstSendModelTimeout ) ||
		      $slots -ge 4 && $name == TestDashboardLayoutNeverOverflows ]]; then
			slow+=("$name")
		else
			names+=("$name")
		fi
	done <<<"$list"
	for name in "${names[@]}"; do
		i=$(( count % (slots - ${#slow[@]}) ))
		patterns[i]+=${patterns[i]:+|}$name
		((count += 1))
	done
	patterns+=("${slow[@]}")
	(( ${#patterns[@]} )) || { echo "No tests discovered in $pkg" >&2; exit 1; }
	echo "$pkg: $((count + ${#slow[@]})) top-level tests in ${#patterns[@]} shards"
	for i in "${!patterns[@]}"; do
		sandbox run_shard "$pkg" "$bin" "$pkg [$((i+1))/${#patterns[@]}]" "${patterns[i]}" &
		pids+=("$!")
	done
}

# One build (including go test's vet checks) for all shards. Keep independent
# process groups so cancelling this script also stops its background tests.
work=$(mktemp -d /tmp/mogu-test.XXXXXX)
cleanup() {
	local pid
	trap '' INT TERM
	for pid in $(jobs -pr); do kill -TERM -- "-$pid" 2>/dev/null || :; done
	wait
	rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
set -m
pids=()
if (( ${#others[@]} )); then
	sandbox go test "${flags[@]}" "${others[@]}" &
	pids+=("$!")
fi
sandbox go test "${flags[@]}" -c -o "$work/" "${hot[@]}"
for pkg in "${hot[@]}"; do
	if [[ $pkg == ./internal/tui ]]; then
		shard "$pkg" "$(( (jobs + 2) / 3 ))"
	else
		shard "$pkg" "$jobs"
	fi
done

# Wait for every sandbox to finish even when an earlier job fails.
status=0
for pid in "${pids[@]}"; do
	wait "$pid" || status=$?
done
exit "$status"
