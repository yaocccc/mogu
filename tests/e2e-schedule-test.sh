#!/usr/bin/env bash
# Run with bash tests/e2e-schedule-test.sh; no build, daemon or browser.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
[[ $HOME == /tmp/mogu-e2e.??????/home ]]
WEB=$HOME/web
mkdir -p "$WEB/e2e"
specs=(
	"$WEB/e2e/alpha.spec.mjs"
	"$WEB/e2e/beta.spec.mjs"
	"$WEB/e2e/codex-live.spec.mjs"
	"$WEB/e2e/dashboard.spec.mjs"
	"$WEB/e2e/plugin-actions.spec.mjs"
	"$WEB/e2e/sidebar.spec.mjs"
	"$WEB/e2e/smoke.spec.mjs"
	"$WEB/e2e/tools.spec.mjs"
	"$WEB/e2e/worker.spec.mjs"
)
touch "${specs[@]}"

# Expected LPT suite order:
# heavy (sidebar prepended) -> worker_batch -> medium -> fast_batch -> rest.
expected_order=(
	"$WEB/e2e/sidebar.spec.mjs"
	"$WEB/e2e/plugin-actions.spec.mjs"
	"$WEB/e2e/tools.spec.mjs $WEB/e2e/worker.spec.mjs"
	"$WEB/e2e/codex-live.spec.mjs"
	"$WEB/e2e/dashboard.spec.mjs $WEB/e2e/smoke.spec.mjs"
	"$WEB/e2e/alpha.spec.mjs"
	"$WEB/e2e/beta.spec.mjs"
)
printf '%s\n' "${expected_order[@]}" | sort > "$HOME/expected"

# Keep jobs live until the scheduler waits. Release one child per join.
mkfifo "$HOME/finish"
run_suite() {
	printf '%s %s %s\n' "$BASHPID" "${browser_ws:-none}" "$*" >> "$HOME/events"
	read -r -t 5 <&3 || return 8
	local arg
	for arg in "$@"; do
		if [[ ${arg##*/} == "$failure.spec.mjs" ]]; then return 7; fi
	done
}

# Record active job count on each wait -n refill/drain.
wait() {
	local rc=0
	if [[ ${1:-} == -n ]]; then
		jobs -pr | wc -l >> "$HOME/slots"
	fi
	printf '\n' >&3
	builtin wait "$@" || rc=$?
	return "$rc"
}

check_pool() {
	local jobs=$1 failure=$2 want=$3 with_pool=${4:-0} got=0
	: > "$HOME/events"
	: > "$HOME/slots"
	(
		if (( with_pool )); then
			browser_ws_pool=(ws://pool-0 ws://pool-1)
			suite_idx=0
		fi
		source "$MOGU_SRC/web/scripts/e2e-schedule.sh"
	) 3<>"$HOME/finish" || got=$?
	if [[ $got != "$want" ]]; then
		printf 'jobs=%s failure=%s: expected status %s, got %s; events:\n' "$jobs" "$failure" "$want" "$got" >&2
		cat "$HOME/events" >&2
		exit 1
	fi
	cut -d ' ' -f 3- "$HOME/events" > "$HOME/actual"
	if (( jobs == 1 )); then
		diff -u <(printf '%s\n' "${expected_order[@]}") "$HOME/actual"
		diff -u <(printf '%s\n' 1 1 1 1 1 1 1) "$HOME/slots"
		if (( with_pool )); then
			cut -d ' ' -f 2 "$HOME/events" > "$HOME/pool"
			diff -u <(printf '%s\n' ws://pool-0 ws://pool-1 ws://pool-0 ws://pool-1 ws://pool-0 ws://pool-1 ws://pool-0) "$HOME/pool"
		fi
	else
		# Concurrent starts can arrive in either order; all 7 suites run with no solo barrier.
		diff -u "$HOME/expected" <(sort "$HOME/actual")
		diff -u <(printf '%s\n' 2 2 2 2 2 2 1) "$HOME/slots"
	fi
}

check_pool 2 none 0
check_pool 2 codex-live 7
check_pool 2 worker 7
check_pool 2 smoke 7
check_pool 1 none 0 1
check_pool 1 sidebar 7 # first refill
check_pool 1 beta 7    # final drain
