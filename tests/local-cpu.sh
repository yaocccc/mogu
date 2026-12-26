#!/usr/bin/env bash
# Local builds and tests share the same CPUs, even across concurrent make runs.
# exec preserves signal handling; affinity and niceness survive sandbox env resets.
set -euo pipefail
full=false
if [[ ${1:-} == --verify ]]; then full=true; shift; fi
if [[ ${_MOGU_LOCAL_CPUS:-} =~ ^[1-9][0-9]*$ && $_MOGU_LOCAL_CPUS == "${MOGU_CPUS:-}" ]]; then
	exec "$@"
fi

cpus=()
if [[ -r /proc/self/status ]] && command -v taskset >/dev/null; then
	# The kernel gives simple ranges even for sparse masks (taskset can
	# abbreviate them using stride syntax). Never expand the caller's mask.
	mask=$(awk '/^Cpus_allowed_list:/ {print $2}' /proc/self/status)
	IFS=, read -ra ranges <<<"$mask"
	for range in "${ranges[@]}"; do
		for ((i=${range%-*}; i<=${range#*-}; i++)); do cpus+=("$i"); done
	done
fi
if (( ${#cpus[@]} )); then
	available=${#cpus[@]}
else
	available=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN || echo 1)
fi

case ${MOGU_CPUS:-} in
	'')
		# Interactive checks use half. Full verification runs two bounded
		# lanes and can borrow idle cores while reserving desktop capacity.
		limit=$(( (available + 1) / 2 ))
		if $full && (( available > 2 )); then limit=$(( available - (available + 7) / 8 )); fi
		;;
	all) limit=$available ;;
	*)
		[[ $MOGU_CPUS =~ ^[1-9][0-9]*$ ]] || { echo 'MOGU_CPUS must be a positive integer or all' >&2; exit 2; }
		limit=$available
		if (( ${#MOGU_CPUS} <= ${#available} && MOGU_CPUS < available )); then limit=$MOGU_CPUS; fi
		;;
esac
export MOGU_CPUS=$limit _MOGU_LOCAL_CPUS=$limit
if (( ${#cpus[@]} )); then
	# Full verification already reserves desktop CPUs. Still yield, but
	# don't starve real-time plugin callbacks behind other CPU-heavy jobs.
	penalty=10
	if $full; then penalty=5; fi
	IFS=,
	exec nice -n "$penalty" taskset -c "${cpus[*]:0:limit}" "$@"
fi
# Without Linux affinity, at least lower priority and limit Go's parallelism.
export GOMAXPROCS=${GOMAXPROCS:-$limit}
exec nice -n 10 "$@"
