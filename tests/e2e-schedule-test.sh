#!/usr/bin/env bash
# Run with bash tests/e2e-schedule-test.sh; no build, daemon or browser.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
[[ $HOME == /tmp/mogu-e2e.??????/home ]]
WEB=$HOME/web
mkdir -p "$WEB/e2e"
specs=("$WEB"/e2e/{codex-live,sidebar,worker,alpha,beta}.spec.mjs)
touch "${specs[@]}"
files=("$WEB"/e2e/*.spec.mjs)
options=()
printf '%s\n' "${specs[@]}" | sort > "$HOME/expected"

# Keep jobs live until the scheduler waits. Release one child per join.
mkfifo "$HOME/finish"
run_suite() {
	printf '%s %s\n' "$BASHPID" "$*" >> "$HOME/events"
	read -r -t 5 <&3 || return 8
	if [[ ${1##*/} == "$failure.spec.mjs" ]]; then return 7; fi
}

# Record the actual join, not just which child happened to start first.
wait() {
	local rc=0
	if [[ $1 == -n ]]; then
		jobs -pr | wc -l >> "$HOME/slots"
	fi
	printf '\n' >&3
	builtin wait "$@" || rc=$?
	if [[ $1 != -n ]]; then printf '%s joined\n' "$1" >> "$HOME/events"; fi
	return "$rc"
}

check_pool() {
	local jobs=$1 failure=$2 want=$3 got=0
	: > "$HOME/events"
	: > "$HOME/slots"
	( source "$MOGU_SRC/web/scripts/e2e-schedule.sh" ) 3<>"$HOME/finish" || got=$?
	mapfile -t events < "$HOME/events"
	if [[ $got != "$want" || ${events[0]-} != *" $WEB/e2e/codex-live.spec.mjs" ||
		${events[1]-} != "${events[0]%% *} joined" ]]; then
		printf 'failure=%s: expected status %s, got %s; events:\n' "$failure" "$want" "$got" >&2
		printf '%s\n' "${events[@]}" >&2
		exit 1
	fi
	cut -d ' ' -f 2- "$HOME/events" | grep -vx joined > "$HOME/actual"
	if (( jobs == 1 )); then
		diff -u <(printf '%s\n' "${specs[@]}") "$HOME/actual"
		diff -u <(printf '%s\n' 1 1 1 1) "$HOME/slots"
	else
		# Concurrent starts can arrive in either order. Refill twice, then drain.
		diff -u "$HOME/expected" <(sort "$HOME/actual")
		diff -u <(printf '%s\n' 2 2 2 1) "$HOME/slots"
	fi
}

check_pool 2 none 0
check_pool 2 codex-live 7
check_pool 2 sidebar 7
check_pool 1 sidebar 7 # first refill
check_pool 1 beta 7    # final drain

# A selection with no special fixtures must still get one sandbox per
# spec, the same bounded pool, and the Node options on every invocation.
files=("$WEB/e2e/alpha.spec.mjs" "$WEB/e2e/beta.spec.mjs")
options=("--test-name-pattern=two words")
jobs=2 failure=none
: > "$HOME/events"
: > "$HOME/slots"
( source "$MOGU_SRC/web/scripts/e2e-schedule.sh" ) 3<>"$HOME/finish"
diff -u <(printf '%s %s\n' "${options[0]}" "${files[0]}" "${options[0]}" "${files[1]}") \
	<(cut -d ' ' -f 2- "$HOME/events" | sort)
diff -u <(printf '%s\n' 2 1) "$HOME/slots"
