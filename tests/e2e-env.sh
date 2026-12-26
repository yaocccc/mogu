#!/usr/bin/env bash
# Source in a dedicated bash (the caller's exported environment is sanitized).
# . tests/e2e-env.sh; mogu_daemon_start; ...; mogu_daemon_stop
# Never overwrite the current shell's exit trap by sourcing twice.
if [[ ${_mogu_e2e_owner:-} == "$BASHPID" ]]; then
	printf 'Use a new Bash shell for each sandbox.\n' >&2
	return 1
fi
# Never reuse an inherited state root, discovery record or daemon PID.
MOGU_SRC=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd) || return 1
# Preserve build caches, not agent homes, tokens, proxies or client endpoints.
if [[ ${GOCACHE:-} != /* || ${GOMODCACHE:-} != /* ]]; then
	_mogu_go_env=$(go env GOCACHE GOMODCACHE) || return 1
	{
		IFS= read -r GOCACHE
		IFS= read -r GOMODCACHE
	} <<<"$_mogu_go_env"
	unset _mogu_go_env
	[[ $GOCACHE == /* && $GOMODCACHE == /* ]] || return 1
fi
while IFS= read -r _mogu_key; do
	case $_mogu_key in
	PATH|PWD|SHLVL|_|LANG|TERM|HOME|GOCACHE|GOMODCACHE|MOGU_SRC|MOGU_KEEP_E2E|MOGU_CHROMIUM|MOGU_BROWSER_WS|PLAYWRIGHT_BROWSERS_PATH|PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD) ;;
	*) unset "$_mogu_key" || return 1 ;;
	esac
done < <(compgen -e)
unset _mogu_key _mogu_daemon_pid
# Runners with extra children override this hook, not the EXIT trap.
mogu_e2e_stop() { mogu_daemon_stop; }

mogu_e2e_cleanup() {
	local status=$1 root=$_mogu_e2e_root
	trap '' HUP INT TERM
	# Nested suites have their own shell and root. Never follow a replaced path.
	[[ $BASHPID == "$_mogu_e2e_owner" && ${MOGU_E2E:-} == "$root" &&
		$root == /tmp/mogu-e2e.?????? && -O $root && ! -L $root &&
		$(command -p stat -c '%d:%i' -- "$root") == "$_mogu_e2e_id" ]] || {
		printf 'Refusing cleanup: sandbox identity changed (%s)\n' "$root" >&2
		return 1
	}
	if ! mogu_e2e_stop || [[ -n $(jobs -p) ]]; then
		printf 'Sandbox shutdown incomplete; kept %s\n' "$root" >&2
		return 1
	fi
	if [[ ${MOGU_KEEP_E2E:-0} == 1 ]]; then
		printf 'Kept sandbox: %s\n' "$root" >&2
	elif (( status != 0 )); then
		# Keep failure evidence, not binaries, caches or session state.
		command -p find "$root" -mindepth 1 -maxdepth 1 \
			! \( -type d -name shots -o -type f \( -name '*.log' -o -name '*.err' \
				-o -name '*.out' -o -name '*.txt' -o -name wire.jsonl \) \) \
			-exec /bin/rm -rf -- {} + || return 1
		command -p rmdir --ignore-fail-on-non-empty -- "$root" || return 1
		if [[ -d $root ]]; then printf 'Failure diagnostics: %s\n' "$root" >&2; fi
	else
		command -p rm -rf -- "$root"
	fi
}

MOGU_E2E=$(mktemp -d /tmp/mogu-e2e.XXXXXX) || return 1
_mogu_e2e_root=$MOGU_E2E
_mogu_e2e_owner=$BASHPID
_mogu_e2e_id=$(command -p stat -c '%d:%i' -- "$MOGU_E2E") || return 1
trap 'mogu_e2e_cleanup "$?" || exit 1' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
export MOGU_SRC MOGU_E2E GOCACHE GOMODCACHE
export HOME="$MOGU_E2E/home" MOGU_STATE_DIR="$MOGU_E2E/state" GOPATH="$MOGU_E2E/go"
export PI_CODING_AGENT_DIR="$MOGU_E2E/agent" MOGU_TEST_DIR="$MOGU_E2E" PI_BIN="$MOGU_SRC/tests/fake_rpc.py"
export CODEX_HOME="$MOGU_E2E/codex" CLAUDE_CONFIG_DIR="$MOGU_E2E/claude"
export XDG_CONFIG_HOME="$HOME/.config" XDG_DATA_HOME="$HOME/.local/share" XDG_CACHE_HOME="$HOME/.cache"
export XDG_RUNTIME_DIR="$MOGU_E2E/run" XDG_STATE_HOME="$HOME/.local/state"
mogu_daemon_start() {
	[[ -z ${_mogu_daemon_pid:-} && ! -e $MOGU_STATE_DIR/daemon.json ]] || return 1
	# Never forward arbitrary flags. PI_BIN is a default, not a request to enable a backend.
	[[ $# == 0 || ( $# == 1 && $1 == --no-plan-usage ) ]] || return 1
	python3 "$MOGU_SRC/tests/e2e-stop.py" --check || return 1
	if [[ ! -e $MOGU_E2E/mogud ]]; then
		cp "$MOGU_SRC/bin/mogud" "$MOGU_E2E/mogud" || return 1
	fi
	(cd "$MOGU_E2E/proj" && exec "$MOGU_E2E/mogud" --state-dir "$MOGU_STATE_DIR" --listen 127.0.0.1:0 \
		--no-plan-usage) >"$MOGU_E2E/daemon.out" 2>"$MOGU_E2E/daemon.err" &
	_mogu_daemon_pid=$!
	for _ in {1..250}; do
		[[ -s $MOGU_STATE_DIR/daemon.json ]] && return 0
		kill -0 "$_mogu_daemon_pid" 2>/dev/null || break
		sleep 0.02
	done
	mogu_daemon_stop
	return 1
}

mogu_daemon_stop() {
	[[ -n ${_mogu_daemon_pid:-} ]] || return 0
	# Pin the process before checking identity: PID reuse after a crash must
	# never signal another daemon. Never take a PID from discovery metadata.
	python3 "$MOGU_SRC/tests/e2e-stop.py" "$_mogu_daemon_pid" "$MOGU_E2E" "$BASHPID" || return 1
	wait "$_mogu_daemon_pid" || :
	unset _mogu_daemon_pid
}

# Leave CODEX_HOME absent so Pi-only tests cannot auto-start a host codex.
# Tests with a Codex fixture create its private directory explicitly.
mkdir -m 700 -p "$MOGU_STATE_DIR" "$PI_CODING_AGENT_DIR" "$CLAUDE_CONFIG_DIR" \
	"$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_CACHE_HOME" "$XDG_RUNTIME_DIR" "$XDG_STATE_HOME" "$MOGU_E2E/proj" || return 1
