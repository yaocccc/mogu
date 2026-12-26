#!/usr/bin/env bash
# make test PKG=./internal/daemon [RUN=Compact] [RACE=1] [JOBS=1]
set -euo pipefail
cd -P "$(dirname "$0")/.."

# Each process gets fresh locks, state and fake backends. e2e-env clears
# exported variables, so pass all arguments before entering the sandbox.
sandbox() (
	. tests/e2e-env.sh || exit 1
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]] || exit 1
	export GORACE=atexit_sleep_ms=0
	"$@"
)

mode=${1:-auto}
if [[ $mode == auto ]]; then
	case ${RACE:-} in
		''|0) mode=test ;;
		1) mode=test-race ;;
		*) echo 'RACE must be 1, 0 or empty' >&2; exit 2 ;;
	esac
fi
case $mode in
	test|test-race) ;;
	*) echo "expected test, test-race, or auto" >&2; exit 2 ;;
esac
if (( $# )); then shift; fi

case ${MOGU_GO_VET:-} in
	''|off) ;;
	*) echo 'MOGU_GO_VET must be off or empty' >&2; exit 2 ;;
esac
case ${MOGU_TEST_CACHE:-} in
	''|0) use_cache=0 ;;
	1) use_cache=1 ;;
	*) echo 'MOGU_TEST_CACHE must be 1, 0 or empty' >&2; exit 2 ;;
esac
case ${NOCACHE:-} in
	''|0) ;;
	1) use_cache=0 ;;
	*) echo 'NOCACHE must be 1, 0 or empty' >&2; exit 2 ;;
esac

cores=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN || echo 4)
jobs=${JOBS:-}
if [[ -z $jobs ]]; then
	# Ordinary wire tests spend much of their time waiting for subprocesses;
	# race instrumentation is CPU-bound, so leave room for the other packages.
	if [[ $mode == test-race ]]; then
		# Hot shards already run t.Parallel() with bounded GOMAXPROCS; size jobs
		# at ~half of budgeted cores so one shard wave saturates CPUs cleanly.
		jobs=$(( (cores + 1) / 2 ))
		if (( jobs > 6 )); then jobs=6; fi
	else
		jobs=$(( (cores * 3 + 3) / 4 ))
		if (( jobs > 8 )); then jobs=8; fi
	fi
fi
[[ $jobs =~ ^([1-9]|[12][0-9]|3[0-2])$ ]] || { echo 'JOBS must be 1..32' >&2; exit 2; }

# test-changed supplies explicit package directories instead of PKG.
has_wildcard=0
if (( $# )); then
	for pkg; do
		[[ $pkg == ./* ]] || { echo 'expected relative package directories' >&2; exit 2; }
		if [[ $pkg == *...* ]]; then has_wildcard=1; fi
	done
elif [[ -n ${PKG:-} ]]; then
	[[ $PKG != -* ]] || { echo 'PKG must be a package pattern' >&2; exit 2; }
	set -- "$PKG"
	if [[ $PKG == *...* ]]; then has_wildcard=1; fi
fi

# Never allow Go test result caching for -race, explicit PKG/RUN, full runs or wildcards.
if [[ $mode == test-race || -n ${PKG:-} || -n ${RUN:-} ]] || (( $# == 0 || has_wildcard )); then
	use_cache=0
fi

flags=()
if (( ! use_cache )); then
	flags+=(-count=1)
fi
if [[ $mode == test-race ]]; then
	flags+=(-race -timeout=600s)
fi
if [[ ${MOGU_GO_VET:-} == off ]]; then
	flags+=(-vet=off)
fi

if [[ -n ${RUN:-} ]]; then
	flags+=("-run=$RUN")
	# -test.list matches -run for plain names and grouped exact test lists.
	# Leave subtests, whitespace rewriting and other regexes to go test.
	top_level='^\^?([A-Za-z0-9_]+|\([A-Za-z0-9_|]+\))\$?$'
	exact_list='^\^([A-Za-z0-9_]+|\([A-Za-z0-9_|]+\))\$$'
	if (( ! $# )) || [[ ! $RUN =~ $top_level ]]; then
		jobs=1
	elif [[ $RUN =~ $exact_list ]]; then
		# Skip multi-sandbox sharding for small exact focused test lists.
		pipes=${RUN//[^|]/}
		if (( ${#pipes} < 25 )); then jobs=1; fi
	fi
fi

# Resolve GOCACHE/GOMODCACHE once so every nested sandbox skips go env forks.
if [[ ${GOCACHE:-} != /* || ${GOMODCACHE:-} != /* ]]; then
	_go_env=$(go env GOCACHE GOMODCACHE)
	{
		IFS= read -r GOCACHE
		IFS= read -r GOMODCACHE
	} <<<"$_go_env"
	export GOCACHE GOMODCACHE
fi

# Without a process watchdog keep go test's own timeout protections.
if (( jobs == 1 )) || ! timeout --foreground --verbose -k 5s 1s true 2>/dev/null; then
	if (( ! $# )); then set -- ./...; fi
	sandbox go test "${flags[@]}" "$@"
	exit
fi

# Expand full runs and any wildcard pattern (e.g. PKG=./..., ./internal/...)
# before hot/others classification so sharding is never bypassed.
if (( ! $# || has_wildcard )); then
	if (( ! $# )); then set -- ./...; fi
	dirs=$(sandbox go list -f '{{.Dir}}' "$@")
	set --
	while IFS= read -r dir; do
		[[ -n $dir ]] || continue
		if [[ $dir == "$PWD" ]]; then
			set -- "$@" .
		elif [[ $dir == "$PWD"/* ]]; then
			set -- "$@" ".${dir#"$PWD"}"
		else
			set -- "$@" "$dir"
		fi
	done <<<"$dirs"
fi

# Only internal/daemon still benefits from process-level sharding (its 65
# sequential t.Setenv tests split cleanly across shards while 709 t.Parallel()
# tests fill GOMAXPROCS inside each shard). internal/tui and backend packages
# now run fast unsharded via t.Parallel().
hot=()
others=()
for pkg; do
	case $pkg in
		./internal/daemon) hot+=("$pkg") ;;
		*) others+=("$pkg") ;;
	esac
done
if (( ! ${#hot[@]} )); then
	sandbox go test "${flags[@]}" "${others[@]}"
	exit
fi

pkg_key() {
	local p=${1#./}
	p=${p//\//_}
	printf '%s\n' "${p:-root}"
}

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
	# Shards already run concurrently; size GOMAXPROCS to fill budgeted cores
	# across the active shard wave without oversubscribing.
	export GOMAXPROCS=${shard_gomax:-2}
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

# Publish only complete runs by atomic rename. Timings are disposable;
# concurrent runs may replace each other's hints but never mix them.
cache="$GOCACHE/mogu-shards"
save_times() {
	local key=$1 tmp
	[[ ! -L $cache ]] && mkdir -p -m 700 "$cache" || return 1
	tmp=$(mktemp "$cache/.times.XXXXXX") || return 1
	sort "$work/$key.test."*.times >"$tmp" && mv -fT "$tmp" "$cache/$key-$mode" || rm -f "$tmp"
}

# One build (including go test's vet checks unless MOGU_GO_VET=off) for all
# shards. Keep independent process groups so cancelling stops background tests.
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

declare -A other_pids=()
declare -A shard_pids=()

other_gomax=0
if (( ${#others[@]} )); then
	other_flags=("${flags[@]}")
	if [[ $mode == test-race ]]; then
		# Keep total active Go -race threads near budgeted cores so other
		# packages and hot shards never thrash caches or starve 100ms Lua loads
		# on hybrid P/E-core CPUs.
		other_gomax=$(( cores >= 10 ? 4 : 2 ))
		other_p=$(( other_gomax >= 4 ? 2 : 1 ))
		other_flags+=(-p "$other_p")
		sandbox env GOMAXPROCS="$other_gomax" go test "${other_flags[@]}" "${others[@]}" &
	else
		other_p=$(( (jobs + 1) / 2 ))
		if (( jobs >= 2 && other_p < 2 )); then other_p=2; elif (( other_p < 1 )); then other_p=1; fi
		other_flags+=(-p "$other_p")
		sandbox go test "${other_flags[@]}" "${others[@]}" &
	fi
	other_pids[$!]=1
fi

# Compile hot test binaries in one shared graph when basenames are distinct,
# renaming immediately to path-safe keys to prevent any basename collision.
declare -A seen_base=()
base_collision=0
for pkg in "${hot[@]}"; do
	base=${pkg##*/}
	if [[ -n ${seen_base[$base]:-} ]]; then base_collision=1; break; fi
	seen_base[$base]=1
done
if (( ! base_collision )); then
	sandbox go test "${flags[@]}" -c -o "$work/" "${hot[@]}"
	for pkg in "${hot[@]}"; do
		key=$(pkg_key "$pkg")
		mv -fT "$work/${pkg##*/}.test" "$work/$key.test"
	done
else
	for pkg in "${hot[@]}"; do
		key=$(pkg_key "$pkg")
		sandbox go test "${flags[@]}" -c -o "$work/$key.test" "$pkg"
	done
fi

# Discover top-level tests for all hot packages in parallel.
list_pids=()
for pkg in "${hot[@]}"; do
	key=$(pkg_key "$pkg")
	bin="$work/$key.test"
	sandbox test_binary "$pkg" "$bin" -test.list="${RUN:-^(Test|Fuzz|Example)}" >"$bin.list" 2>"$bin.err" &
	list_pids+=("$!")
done
list_status=0
for pid in "${list_pids[@]}"; do
	wait "$pid" || list_status=$?
done
for pkg in "${hot[@]}"; do
	key=$(pkg_key "$pkg")
	bin="$work/$key.test"
	if [[ -s $bin.err ]]; then awk 1 "$bin.err" >&2; fi
done
if (( list_status )); then
	for pid in "${!other_pids[@]}"; do wait "$pid" || :; done
	exit "$list_status"
fi

# Plan balanced shards across all hot packages into one unified LPT queue.
queue_file="$work/queue.tsv"
: >"$queue_file"
sharded_keys=()
for pkg in "${hot[@]}"; do
	key=$(pkg_key "$pkg")
	bin="$work/$key.test"
	list=$(<"$bin.list")
	if [[ -n ${RUN:-} && ! $list =~ ^(Test|Fuzz|Example) ]]; then
		sandbox go test "${flags[@]}" "$pkg" &
		other_pids[$!]=1
		continue
	fi
	if [[ $mode == test-race ]]; then
		slots=$(( jobs > 6 ? 6 : jobs ))
		if (( ${#others[@]} && cores > other_gomax )); then
			fit=$(( (cores - other_gomax) / 2 ))
			if (( fit < 1 )); then fit=1; fi
			if (( slots > fit )); then slots=$fit; fi
		fi
		shard_gomax=$(( cores / slots ))
		if (( shard_gomax < 2 )); then shard_gomax=2; elif (( shard_gomax > 3 )); then shard_gomax=3; fi
	else
		slots=$(( jobs > 8 ? 8 : jobs ))
		shard_gomax=2
	fi
	cache_file="$cache/$key-$mode"
	if [[ ! -f $cache_file && -f "$cache/${pkg##*/}-$mode" ]]; then
		cache_file="$cache/${pkg##*/}-$mode"
	fi
	plan=$(python3 -I tests/test-shards.py --with-loads "$slots" "$cache_file" <<<"$list")
	mapfile -t -s 1 shard_rows <<<"$plan"
	total=${#shard_rows[@]}
	echo "$pkg: ${plan%%$'\n'*} top-level tests in $total shards"
	sharded_keys+=("$key")
	for i in "${!shard_rows[@]}"; do
		row=${shard_rows[i]}
		est=${row%%$'\t'*}
		pat=${row#*$'\t'}
		printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$est" "$pkg" "$key" "$i" "$total" "$pat" >>"$queue_file"
	done
done

LC_ALL=C sort -t $'\t' -k1,1gr "$queue_file" >"$work/queue.sorted"

status=0
reap_one() {
	local rc=0 done_pid=''
	wait -n -p done_pid || rc=$?
	if [[ -n $done_pid ]]; then
		unset 'shard_pids[$done_pid]' 'other_pids[$done_pid]'
	fi
	if (( rc != 0 && rc != 127 )); then
		status=$rc
	fi
}

# Work-stealing bounded shard pool: longest estimated shards start first, and
# every completed shard immediately frees a slot for the next waiting shard.
while IFS=$'\t' read -r _est pkg key idx total pat; do
	while (( ${#shard_pids[@]} >= jobs )); do
		reap_one
	done
	sandbox run_shard "$pkg" "$work/$key.test" "$pkg [$((idx+1))/$total]" "$pat" "$idx" &
	shard_pids[$!]=1
done <"$work/queue.sorted"

while (( ${#shard_pids[@]} > 0 || ${#other_pids[@]} > 0 )); do
	reap_one
done

if [[ $status == 0 && -z ${RUN:-} ]]; then
	for key in "${sharded_keys[@]}"; do save_times "$key" || :; done
fi
exit "$status"
