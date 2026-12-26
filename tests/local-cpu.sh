#!/usr/bin/env bash
# Local builds and tests share the same CPUs, even across concurrent make runs.
# exec preserves signal handling; affinity and niceness survive sandbox env resets.
set -euo pipefail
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
	if (( available > 1 )); then
		# On hybrid CPUs (P-cores, E-cores, LP-E cores), rank allowed CPUs by
		# capacity descending (tie-break CPU ID ascending) before slicing so
		# default subsets pick fast cores instead of landing on LP-E cores.
		cap_lines=()
		have_cap=0
		for c in "${cpus[@]}"; do
			cap=0
			if [[ -r /sys/devices/system/cpu/cpu$c/cpu_capacity ]]; then
				read -r cap < "/sys/devices/system/cpu/cpu$c/cpu_capacity" || cap=0
				have_cap=1
			elif [[ -r /sys/devices/system/cpu/cpu$c/cpufreq/cpuinfo_max_freq ]]; then
				read -r cap < "/sys/devices/system/cpu/cpu$c/cpufreq/cpuinfo_max_freq" || cap=0
				have_cap=1
			fi
			[[ $cap =~ ^[0-9]+$ ]] || cap=0
			cap_lines+=("$cap $c")
		done
		if (( have_cap )); then
			mapfile -t cpus < <(printf '%s\n' "${cap_lines[@]}" | sort -k1,1nr -k2,2n | awk '{print $2}')
		fi
	fi
else
	available=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN || echo 1)
fi

case ${MOGU_CPUS:-} in
	'')
		case ${MOGU_CPU_PROFILE:-} in
			''|default) limit=$(( (available + 1) / 2 )) ;;
			verify) limit=$(( available > 2 ? (available * 3) / 4 : available )) ;;
			*) echo 'MOGU_CPU_PROFILE must be verify, default or empty' >&2; exit 2 ;;
		esac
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
	IFS=,
	exec nice -n 10 taskset -c "${cpus[*]:0:limit}" "$@"
fi
# Without Linux affinity, at least lower priority and limit Go's parallelism.
export GOMAXPROCS=${GOMAXPROCS:-$limit}
exec nice -n 10 "$@"
