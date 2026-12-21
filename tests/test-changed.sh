#!/usr/bin/env bash
# make test-changed or make test-fast [JOBS=2] [RUN=Compact] [RACE=1]
# Compare tracked and untracked changes against HEAD, without reverse Go
# dependencies or browser tests. See CONTRIBUTING.md for selection rules.
set -euo pipefail
# Keep Git classification and focused-test summaries in the parent shell.
shopt -s lastpipe
cd "$(dirname "$0")/.."
unset PKG # the package list below replaces it
case ${RACE:-} in
	'') mode=test ;;
	1) mode=test-race ;;
	*) echo 'RACE must be 1 or empty' >&2; exit 2 ;;
esac
fast=false
if [[ ${1:-} == --fast && -z ${RUN:-} ]]; then fast=true; fi

# Web modes: source/tests (Vitest related), readers (Go changes), or all.
full=false web='' theme=''
declare -A web_readers=() # Web tests that read Go sources outside the import graph.
declare -A by_pkg=() # Space-separated indexes, never paths.
pkgs=() chg_file=() web_files=()

# has_go reports whether dir is a buildable package directory with Go files.
has_go() {
	local d=$1 part parts
	IFS=/ read -ra parts <<<"$d"
	for part in "${parts[@]}"; do
		[[ $part == testdata || $part == vendor || $part == [._]* ]] && return 1
	done
	compgen -G "$d/*.go" >/dev/null
}

add_pkg() {
	local d=$1
	[[ -n ${by_pkg[$d]:-} ]] || pkgs+=("./$d")
	by_pkg[$d]+=" ${#chg_file[@]}"
	chg_file+=("$2")
}

classify() {
	local f=$1 d=$1 file kind
	case $f in
	*.md | docs/* | LICENSE*) return ;;
	examples/plugins/*.lua)
		add_pkg internal/daemon/plugin "$f"
		# The daemon wire tests also load these examples at runtime.
		for file in internal/daemon/{plugin*,tool_usage_example}_test.go; do
			add_pkg internal/daemon "$file"
		done
		return ;;
	internal/proto/proto.go | internal/proto/routes.go | internal/view/*.go)
		if [[ $f != *_test.go ]]; then web_readers[tests/contract.test.ts]=1; fi ;;
	internal/daemon/backend/*.go)
		# The Web guard derives backend names from top-level factory filenames.
		if [[ ${f%/*} == internal/daemon/backend && $f != *_test.go ]]; then
			web_readers[tests/backend-boundary.test.ts]=1
		fi ;;
	web/*)
		case $f in
		# Only the theme guard reads src/*.test.ts. An explicit change selects it already.
		web/src/*.test.ts) kind=tests; theme=${theme:-needed} ;;
		web/tests/themes.test.ts) kind=tests; theme=selected ;;
		web/tests/*.test.ts) kind=tests ;;
		web/src/*.ts | web/src/*.vue | web/src/*.js) kind=source ;;
		*) kind=all ;;
		esac
		# A named test always matches itself and can mask an unmatched source.
		web=${web:-$kind}
		if ! $fast || [[ ! -f $f || $web != "$kind" ]]; then web=all; fi
		web_files+=("${f#web/}")
		return ;;
	tests/fixtures/transcript.json)
		add_pkg internal/tui "$f"
		web=all; return ;;
	tests/multi-backend/trace/mixed.json)
		# Shared by the daemon, TUI and web/tests/client-trace.test.ts.
		full=true web=all; return ;;
	go.mod | go.sum | tests/*) full=true; return ;;
	esac
	# Resources belong to the nearest package. A deleted Go file whose
	# directory lost its package must trigger a full run, not a parent run.
	while [[ $d == */* ]]; do
		d=${d%/*}
		if [[ -n ${by_pkg[$d]:-} ]] || has_go "$d"; then
			add_pkg "$d" "$f"
			return
		fi
		if [[ $f == *.go && ! -e $f ]]; then break; fi
	done
	if [[ $f == *.go ]]; then full=true; fi
}

# focus_pkg prints a -run pattern for package dir d, or nothing when the
# package must run whole.
focus_pkg() {
	local d=$1 i f files=()
	declare -A checked=()
	for i in ${by_pkg[$d]}; do
		f=${chg_file[i]}
		[[ $f == *.go && -f $f && ${f%/*} == "$d" ]] || return 0
		if [[ $f != *_test.go ]]; then f=${f%.go}_test.go; fi
		[[ -f $f ]] || return 0
		[[ -n ${checked[$f]:-} ]] && continue
		checked[$f]=1
		files+=("./$f")
	done
	# Scan once per package. Every file needs a Test or Fuzz; examples
	# without Output comments don't run, and TestMain isn't a test.
	awk '
		/^func (Test|Fuzz|Example)([A-Z0-9_][A-Za-z0-9_]*)?\(/ {
			sub(/\(.*/, "", $2)
			if ($2 == "TestMain") next
			if ($2 ~ /^(Test|Fuzz)/) found[FILENAME] = 1
			if (!seen[$2]++) names = names (names ? "|" : "") $2
		}
		END {
			for (i = 1; i < ARGC; i++) if (!found[ARGV[i]]) exit
			print names
		}
	' "${files[@]}"
}

if ! git rev-parse --verify -q HEAD >/dev/null; then
	echo 'test-changed: no HEAD commit; running every Go package.'
	full=true
else
	{
		git diff --name-only --no-renames -z HEAD -- &&
		git ls-files -z --others --exclude-standard
	} | while IFS= read -r -d '' f; do classify "$f"; done
fi

if ((${#web_readers[@]})); then
	if [[ -n $web ]]; then web=all; else web=readers; fi
fi
if ! $full && [[ -z $web ]] && ((${#pkgs[@]} == 0)); then
	echo 'test-changed: no matching Go packages or Web unit tests for changes against HEAD.'
	exit 0
fi

echo "test-changed: Go mode $mode; no general reverse dependency or browser E2E coverage."
if $fast; then
	echo 'test-fast: focused tests only; helpers in changed test files may affect tests not run. Use make test-changed for whole packages.'
fi
status=0
focused=()
if $fast && ! $full && ((${#pkgs[@]})); then
	whole=() pattern=''
	for p in "${pkgs[@]}"; do
		names=$(focus_pkg "${p#./}") || names=''
		if [[ -n $names ]]; then
			focused+=("$p")
			pattern+=${pattern:+|}$names
		else
			whole+=("$p")
		fi
	done
	pkgs=("${whole[@]}")
	if ((${#focused[@]})); then
		# One build across packages. A shared name may run an extra test.
		pattern="^($pattern)\$"
		echo "Go (focused): ${focused[*]} -run '$pattern'"
		# Stream shard progress; retain only possible fallback markers.
		markers=''
		if RUN=$pattern bash tests/go-test.sh "$mode" "${focused[@]}" |
			while IFS= read -r line || [[ -n $line ]]; do
				printf '%s\n' "$line"
				if [[ $line == *'[no test'* ]]; then markers+="$line"$'\n'; fi
			done; then
			# Fall back only for empty matches, never retry a failed run.
			module=''
			while read -r result pkg details; do
				if [[ $result == '?' && $details == '[no test files]' ]]; then
					echo "Go: no buildable tests in $pkg; check build constraints." >&2
					status=1
				elif [[ $result == ok && $details == *'[no tests to run]'* ]]; then
					[[ -n $module ]] || module=$(awk '$1 == "module" {print $2; exit}' go.mod)
					echo "Go: no matching tests in $pkg; running the whole package."
					pkgs+=("./${pkg#"$module/"}")
				fi
			done <<<"$markers"
		else
			status=$?
		fi
	fi
fi
if $full; then
	echo 'Go: shared or uncertain change (go.mod, tests/, removed package); running every package.'
	bash tests/go-test.sh "$mode" || status=$?
elif ((${#pkgs[@]})); then
	echo "Go: ${pkgs[*]}"
	bash tests/go-test.sh "$mode" "${pkgs[@]}" || status=$?
elif ((${#focused[@]} == 0)); then
	echo 'Go: no changed packages.'
fi

if [[ -z $web ]]; then exit "$status"; fi
if [[ ! -d web/node_modules ]]; then
	echo 'Web: web/node_modules is missing; run (cd web && npm ci) first.' >&2
	exit 1
fi
cd web

unit=(npm test)
if [[ $web == readers ]]; then
	unit+=(-- "${!web_readers[@]}")
elif [[ $web != all ]]; then
	echo "Web (focused): vitest related ${web_files[*]}"
	out=$(node_modules/.bin/vitest related --run "${web_files[@]}" 2>&1) || {
		status=$?
		printf '%s\n' "$out" >&2
		exit "$status"
	}
	printf '%s\n' "$out"
	# Keep direct scans separate so they cannot hide an empty related set.
	if [[ $out == *'No affected test files found'* || $out == *'No test files found'* ]]; then
		echo 'Web: no related tests; running all unit tests.'
	elif [[ $web == source ]]; then
		unit+=(-- tests/security.test.ts tests/backend-boundary.test.ts tests/themes.test.ts)
	elif [[ $theme == needed ]]; then
		unit+=(-- tests/themes.test.ts)
	else
		exit "$status"
	fi
fi
echo "Web: ${unit[*]}"
"${unit[@]}" || status=$?
exit "$status"
