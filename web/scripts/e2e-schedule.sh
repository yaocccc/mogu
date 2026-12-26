# Sourced by e2e.sh for full runs; uses WEB, jobs and run_suite and exits.
# Launch the heaviest suites and batches first (LPT) and refill each free slot immediately.
status=0
heavy=()
worker_batch=()
fast_batch=()
medium=()
rest=()
for spec in "$WEB"/e2e/*.spec.mjs; do
	case ${spec##*/} in
		sidebar.spec.mjs) heavy=("$spec" "${heavy[@]}") ;;
		plugin-actions.spec.mjs|transcript.spec.mjs) heavy+=("$spec") ;;
		tools.spec.mjs|worker.spec.mjs) worker_batch+=("$spec") ;;
		smoke.spec.mjs|secure.spec.mjs|viewport.spec.mjs|dashboard.spec.mjs) fast_batch+=("$spec") ;;
		codex-live.spec.mjs|daemons.spec.mjs|mobile-composer.spec.mjs|mobile-nav.spec.mjs|multi-backend.spec.mjs|summary.spec.mjs|themes.spec.mjs) medium+=("$spec") ;;
		*) rest+=("$spec") ;;
	esac
done

running=0
launch_suite() {
	if (( running == jobs )); then
		wait -n || status=$?
	else
		(( running += 1 ))
	fi
	if [[ -n ${browser_ws_pool+x} ]] && (( ${#browser_ws_pool[@]} > 0 )); then
		browser_ws=${browser_ws_pool[$((suite_idx % ${#browser_ws_pool[@]}))]}
		suite_idx=$((suite_idx + 1))
	fi
	run_suite "$@" &
}

for spec in "${heavy[@]}"; do
	launch_suite "$spec"
done
if (( ${#worker_batch[@]} )); then
	launch_suite "${worker_batch[@]}"
fi
for spec in "${medium[@]}"; do
	launch_suite "$spec"
done
if (( ${#fast_batch[@]} )); then
	launch_suite "${fast_batch[@]}"
fi
for spec in "${rest[@]}"; do
	launch_suite "$spec"
done
while (( running > 0 )); do
	wait -n || status=$?
	running=$(( running - 1 ))
done
exit "$status"
