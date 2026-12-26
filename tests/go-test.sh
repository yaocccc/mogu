#!/usr/bin/env bash
# make test PKG=./internal/daemon [RUN=Compact] [RACE=1] [JOBS=1]
set -euo pipefail
cd -P "$(dirname "$0")/.."

# Each process gets fresh locks, state and fake backends. e2e-env clears
# exported variables, so pass all arguments before entering the sandbox.
# Call in a subshell or with &: the job leader itself must run the sandbox
# EXIT trap, so waiting for the job also waits for private root cleanup.
sandbox() {
	. tests/e2e-env.sh || exit 1
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]] || exit 1
	# t.TempDir and short-lived native homes must also be reclaimed if
	# SIGTERM prevents the Go test process from running its cleanups.
	export TMPDIR="$MOGU_E2E" GORACE=atexit_sleep_ms=0
	"$@"
}

mode=${1:-auto}
preview=false
if [[ $mode == auto ]]; then
	case ${PLAN:-} in
		''|0) ;;
		1) preview=true ;;
		*) echo 'PLAN must be 1, 0 or empty' >&2; exit 2 ;;
	esac
	case ${RACE:-} in
		''|0) mode=test ;;
		1) mode=test-race ;;
		*) echo 'RACE must be 1, 0 or empty' >&2; exit 2 ;;
	esac
fi
flags=(-count=1)
case $mode in
	test) ;;
	test-race) flags+=(-race -timeout=600s) ;;
	*) echo "expected test, test-race, or auto" >&2; exit 2 ;;
esac
if (( $# )); then shift; fi
jobs=${JOBS:-}
if [[ -z $jobs ]]; then
	cores=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN || echo 4)
	# Each daemon shard can also start several native subprocesses. Leave
	# room for TUI and the other packages, especially under instrumentation.
	if [[ $mode == test-race ]]; then
		jobs=$(( (cores * 3 + 3) / 4 ))
	else
		jobs=$cores
	fi
	if (( jobs > 12 )); then jobs=12; fi
fi
[[ $jobs =~ ^([1-9]|[12][0-9]|3[0-2])$ ]] || { echo 'JOBS must be 1..32' >&2; exit 2; }

# An automatic selection is checked against the current binary, including
# when JOBS=1. Manual RUN regexes keep go test's native matching semantics.
focus=()
if [[ ${1:-} == --focus ]]; then
	[[ $# -ge 3 && $2 == ./* && -z ${RUN:-} ]] || { echo 'expected --focus ./package TestNames...' >&2; exit 2; }
	focus=("${@:3}")
	set -- "$2"
fi
# test-changed supplies explicit package directories instead of PKG.
if (( $# )); then
	for pkg; do
		[[ $pkg == ./* ]] || { echo 'expected relative package directories' >&2; exit 2; }
	done
elif [[ -n ${PKG:-} ]]; then
	[[ $PKG != -* ]] || { echo 'PKG must be a package pattern' >&2; exit 2; }
	set -- "$PKG"
fi
if [[ -n ${RUN:-} ]]; then
	flags+=("-run=$RUN")
	# Shard only simple substrings. Leave all regular expressions
	# (including anchored names and subtests) to Go.
	if (( ! $# )) || [[ ! $RUN =~ ^[A-Za-z0-9_]+$ ]]; then jobs=1; fi
fi
if $preview; then
	printf 'Targeted Go (explicit PKG/RUN, up to %s jobs): go test %s %s\n' "$jobs" "${flags[*]}" "${*:-./...}"
	exit
fi
# Without a process watchdog keep go test's own timeout protections.
if (( jobs == 1 && ! ${#focus[@]} )) || ! timeout --foreground --verbose -k 5s 1s true 2>/dev/null; then
	if (( ${#focus[@]} )); then echo 'No watchdog; checking whole package' >&2; fi
	if (( ! $# )); then set -- ./...; fi
	(sandbox go test "${flags[@]}" "$@")
	exit
fi
# Keep extra shards out of full and multi-package runs.
focused_slots=0
if (( ${#focus[@]} )); then
	focused_slots=$jobs
elif (( $# == 1 )); then
	case $1 in
		./internal/daemon/backend/pi/runtime|./internal/daemon/backend/codex) focused_slots=$(( jobs < 3 ? jobs : 3 )) ;;
	esac
fi
# The explicit full selector (including CI) must use the same scheduler.
if (( ! $# )) || [[ $# == 1 && $1 == ./... ]]; then
	set --
	dirs=$(sandbox go list -f '{{.Dir}}' ./...)
	while IFS= read -r dir; do set -- "$@" ".${dir#"$PWD"}"; done <<<"$dirs"
fi
hot=()
others=()
for pkg; do
	case $pkg in
		./internal/daemon|./internal/tui) hot+=("$pkg") ;;
		*)
			if (( focused_slots )); then hot+=("$pkg"); else others+=("$pkg"); fi
			;;
	esac
done
if (( ! ${#hot[@]} )); then
	(sandbox go test "${flags[@]}" "${others[@]}")
	exit
fi

# testing's timer doesn't cover initialization or -list. Allow a minute
# beyond its 600s deadline for stack dumps; stay in the sandbox's job group.
# Both callers capture to private files, not pipes that descendants can hold.
test_binary() {
	local dir=$1 bin=$2
	shift 2
	cd "$dir" || return
	timeout --foreground --verbose -k 5s 660s "$bin" -test.paniconexit0 "$@"
}

run_shard() {
	local dir=$1 bin=$2 label=$3 pattern=$4 start=$SECONDS output="$2.$5.log"
	# Shards already run concurrently. Avoid a full CPU-sized runtime per
	# process, but keep multiple threads for concurrency and race checks.
	export GOMAXPROCS=2
	if test_binary "$dir" "$bin" -test.v -test.timeout=600s -test.run="^($pattern)$" >"$output" 2>&1; then
		# Only top-level timings, never test logs or subtest names.
		awk '/^--- PASS: (Test|Fuzz|Example)[[:alnum:]_]* \([0-9.]+s\)$/ {
			print $3, substr($4, 2, length($4)-3)
		}' "$output" >"$bin.$5.times" || :
		printf 'ok\t%s\t%ss\n' "$label" "$(( SECONDS - start ))"
	else
		awk '!/^(=== (RUN |PAUSE |CONT |NAME )| *--- (PASS|SKIP): )/' "$output" >&2
		printf 'FAIL\t%s\n' "$label" >&2
		return 1
	fi
}

shard() {
	local pkg=$1 slots=$2 bin="$work/${1##*/}.test" list plan i
	local patterns=() status=0
	sandbox test_binary "$pkg" "$bin" -test.list="${RUN:-^(Test|Fuzz|Example)}" >"$bin.list" 2>"$bin.err" &
	wait "$!" || status=$?
	if [[ -s $bin.err ]]; then awk 1 "$bin.err" >&2; fi
	if (( status )); then return "$status"; fi
	list=$(<"$bin.list")
	# Preserve go test's package path and no-match diagnostic.
	if [[ -n ${RUN:-} && ! $list =~ ^(Test|Fuzz|Example) ]]; then
		sandbox go test "${flags[@]}" "$pkg" &
		pids+=("$!")
		return
	fi
	plan=$(python3 -I tests/test-shards.py "$slots" "$cache/${pkg##*/}-$mode" "${focus[@]}" <<<"$list")
	mapfile -t -s 1 patterns <<<"$plan"
	echo "$pkg: ${plan%%$'\n'*} top-level tests in ${#patterns[@]} shards"
	for i in "${!patterns[@]}"; do
		sandbox run_shard "$pkg" "$bin" "$pkg [$((i+1))/${#patterns[@]}]" "${patterns[i]}" "$i" &
		pids+=("$!")
	done
}

# Publish only complete runs by atomic rename. Timings are disposable;
# concurrent runs may replace each other's hints but never mix them.
cache=$(go env GOCACHE)/mogu-shards
save_times() {
	local pkg=$1 tmp
	[[ ! -L $cache ]] && mkdir -p -m 700 "$cache" || return 1
	tmp=$(mktemp "$cache/.times.XXXXXX") || return 1
	sort "$work/$pkg.test."*.times >"$tmp" && mv -fT "$tmp" "$cache/$pkg-$mode" || rm -f "$tmp"
}

# One build (including go test's vet checks) for all shards. Keep independent
# process groups so cancelling this script also stops its background tests.
work=$(mktemp -d /tmp/mogu-test.XXXXXX)
cleanup() {
	local pid
	trap '' HUP INT TERM
	# A stopped member cannot act on TERM until continued.
	for pid in $(jobs -pr; jobs -ps); do
		kill -TERM -- "-$pid" 2>/dev/null || continue
		kill -CONT -- "-$pid" 2>/dev/null || :
	done
	wait
	rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
set -m

# A single name needs neither a separate build nor discovery. Go returns
# success on zero matches, so require an actual test start before accepting
# success. A failing run must never trigger the stale-name fallback.
if (( ${#focus[@]} == 1 )); then
	name=${focus[0]}
	[[ $name =~ ^[A-Za-z0-9_]+$ ]] || exit 2
	sandbox go test "${flags[@]}" -v "-run=^$name$" "$1" >"$work/result" &
	wait "$!" || { status=$?; awk 1 "$work/result" >&2; exit "$status"; }
	if grep -Eq "^=== RUN[[:space:]]+$name$" "$work/result"; then
		printf 'ok\t%s\t%s\n' "$1" "$name"
		exit
	fi
	echo "No match for $name; checking whole package" >&2
	focus=()
fi

pids=()
if (( ${#others[@]} )); then
	other_flags=("${flags[@]}")
	if [[ $mode == test-race ]]; then
		# Cap package and t.Parallel fan-out while hot -race shards share the
		# same CPUs; targeted runs without hot packages exit above at full speed.
		# Three slots at six daemon shards avoid serializing the backend,
		# catalog and rendering suites behind each other on an 8-core budget.
		other_p=$(( 1 + jobs / 3 ))
		if (( other_p > 4 )); then other_p=4; fi
		other_flags+=(-p "$other_p" -parallel 2)
		sandbox env GOMAXPROCS=2 go test "${other_flags[@]}" "${others[@]}" &
	else
		sandbox go test "${other_flags[@]}" "${others[@]}" &
	fi
	pids+=("$!")
fi
# Bash defers traps during a foreground compile. Like -test.list, give it
# its own job and wait interruptibly, failing immediately on build errors.
sandbox go test "${flags[@]}" -c -o "$work/" "${hot[@]}" &
wait "$!"
for pkg in "${hot[@]}"; do
	if [[ $pkg == ./internal/tui ]]; then
		slots=$(( (jobs + 2) / 3 ))
		shard "$pkg" "$slots"
	elif (( focused_slots )); then
		shard "$pkg" "$focused_slots"
	else
		shard "$pkg" "$jobs"
	fi
done

# Wait for every sandbox to finish even when an earlier job fails.
status=0
for pid in "${pids[@]}"; do
	wait "$pid" || status=$?
done
if [[ $status == 0 && -z ${RUN:-} ]] && (( ! ${#focus[@]} )); then
	for pkg in "${hot[@]}"; do save_times "${pkg##*/}" || :; done
fi
exit "$status"
