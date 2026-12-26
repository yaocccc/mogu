# Full and selected runs share one pool. Each file owns its daemon and browser.
# Start the longest suites early, then refill each free slot immediately.
status=0
long=()
rest=()
for spec in "${files[@]}"; do
	case ${spec##*/} in
		codex-live.spec.mjs)
			# Avoid competing with other browsers during the long-output deadline.
			run_suite "${options[@]}" "$spec" &
			wait "$!" || status=$?
			;;
		sidebar.spec.mjs|plugin-actions.spec.mjs) long=("$spec" "${long[@]}") ;;
		daemons.spec.mjs|mobile-nav.spec.mjs|transcript.spec.mjs|tools.spec.mjs|themes.spec.mjs|composer.spec.mjs|worker.spec.mjs) long+=("$spec") ;;
		*) rest+=("$spec") ;;
	esac
done

running=0
for spec in "${long[@]}" "${rest[@]}"; do
	if (( running == jobs )); then
		wait -n || status=$?
	else
		(( running += 1 ))
	fi
	run_suite "${options[@]}" "$spec" &
done
while (( running > 0 )); do
	wait -n || status=$?
	running=$(( running - 1 ))
done
exit "$status"
