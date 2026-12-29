#!/usr/bin/env bash
# Local builds and tests share the same CPUs, even across concurrent make runs.
# exec preserves signal handling; affinity and niceness survive sandbox env resets.
set -euo pipefail
full=false
balanced=false
case ${1:-} in
	--verify) full=true; shift ;;
	--balanced) [[ ${MOGU_CPUS:-} == all ]] || balanced=true; shift ;;
esac
if [[ ${_MOGU_LOCAL_CPUS:-} =~ ^[1-9][0-9]*$ && $_MOGU_LOCAL_CPUS == "${MOGU_CPUS:-}" ]]; then
	exec "$@"
fi

# /proc and sysfs both use lists of ranges, including for sparse masks.
expand_mask() {
	local ranges range i
	IFS=, read -ra ranges <<<"$1"
	for range in "${ranges[@]}"; do
		for ((i=${range%-*}; i<=${range#*-}; i++)); do echo "$i"; done
	done
}

cpus=()
if [[ -r /proc/self/status ]] && command -v taskset >/dev/null; then
	mask=$(awk '/^Cpus_allowed_list:/ {print $2}' /proc/self/status)
	mapfile -t cpus < <(expand_mask "$mask")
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
if $balanced; then
	# Keep small budgets and explicit worker counts intact.
	if (( limit > 4 )); then export JOBS=${JOBS:-4}; fi
	if (( limit > 2 )); then export MOGU_E2E_JOBS=${MOGU_E2E_JOBS:-2}; fi
	# Respect an explicit I/O class inherited from the caller.
	if [[ $(LC_ALL=C ionice -p "$$" 2>/dev/null) == none:* ]]; then
		ionice -c 2 -n 6 -p "$$" 2>/dev/null || :
	fi

	# On hybrid CPUs leave half the allowed performance CPUs for the
	# desktop. Use them last if an explicit budget needs more CPUs.
	if (( ${#cpus[@]} )) && [[ -r /sys/devices/cpu_atom/cpus ]] &&
		read -r mask 2>/dev/null </sys/devices/cpu_core/cpus; then
		is_perf=()
		while read -r i; do is_perf[i]=1; done < <(expand_mask "$mask")
		perf=() other=()
		for i in "${cpus[@]}"; do
			if [[ ${is_perf[i]:-} ]]; then perf+=("$i"); else other+=("$i"); fi
		done
		if (( ${#perf[@]} && ${#other[@]} )); then
			reserve=$(( ${#perf[@]} / 2 ))
			cpus=("${perf[@]:reserve}" "${other[@]}" "${perf[@]:0:reserve}")
		fi
	fi
fi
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
