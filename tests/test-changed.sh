#!/usr/bin/env bash
# make test-changed or make test-fast [BASE=main] [JOBS=2] [RUN=Compact] [RACE=1] [E2E=1]
# Compare tracked and untracked changes against BASE (default HEAD).
# --fast stays on directly changed focused Go tests and Vitest related tests.
# Default mode adds Go reverse dependencies, doc/infra checks, and targeted E2E hints (or runs with E2E=1).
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
case ${E2E:-} in
	''|0) run_e2e=false ;;
	1) run_e2e=true ;;
	*) echo 'E2E must be 1, 0 or empty' >&2; exit 2 ;;
esac
fast=false
if [[ ${1:-} == --fast && -z ${RUN:-} ]]; then fast=true; fi

# Web modes: source/tests (Vitest related), readers (Go changes), or all.
full=false docs=false infra=false web='' theme=''
declare -A web_readers=() # Web tests that read Go sources outside the import graph.
declare -A e2e_specs=()   # Targeted browser specs affected by changed files.
declare -A by_pkg=()      # Space-separated indexes, never paths.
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

add_e2e() {
	local spec
	for spec; do e2e_specs[$spec]=1; done
}

classify_web_e2e() {
	case $1 in
	web/e2e/*.spec.mjs) add_e2e "${1#web/}" ;;
	web/e2e/*.mjs) add_e2e e2e/smoke.spec.mjs ;;
	web/scripts/e2e-schedule.sh) infra=true; add_e2e e2e/smoke.spec.mjs ;;
	web/scripts/e2e.sh) add_e2e e2e/smoke.spec.mjs ;;
	web/src/features/sidebar/*) add_e2e e2e/sidebar.spec.mjs e2e/mobile-nav.spec.mjs ;;
	web/src/features/composer/*) add_e2e e2e/composer.spec.mjs e2e/mobile-composer.spec.mjs ;;
	web/src/features/transcript/*) add_e2e e2e/transcript.spec.mjs ;;
	web/src/features/daemons/*) add_e2e e2e/daemons.spec.mjs ;;
	web/src/features/dashboard/*) add_e2e e2e/dashboard.spec.mjs ;;
	web/src/features/dialogs/*) add_e2e e2e/dialogs.spec.mjs ;;
	web/src/features/plugins/*) add_e2e e2e/plugin-actions.spec.mjs e2e/summary.spec.mjs ;;
	web/src/features/tools/*) add_e2e e2e/tools.spec.mjs e2e/worker.spec.mjs ;;
	web/src/features/inspector/*) add_e2e e2e/tools.spec.mjs e2e/file-preview.spec.mjs ;;
	web/src/features/settings/* | web/src/styles/*) add_e2e e2e/themes.spec.mjs ;;
	web/src/features/fork/*) add_e2e e2e/transcript.spec.mjs e2e/sidebar.spec.mjs ;;
	web/src/features/subsession/*) add_e2e e2e/worker.spec.mjs ;;
	web/src/features/notices/*) add_e2e e2e/dialogs.spec.mjs ;;
	web/src/protocol/*) add_e2e e2e/secure.spec.mjs e2e/smoke.spec.mjs ;;
	web/src/shell/*) add_e2e e2e/shell.spec.mjs e2e/viewport.spec.mjs ;;
	web/src/stores/*) add_e2e e2e/smoke.spec.mjs e2e/sidebar.spec.mjs e2e/transcript.spec.mjs ;;
	esac
}

classify() {
	local f=$1 d=$1 file kind
	case $f in
	*.md | docs/* | LICENSE*) docs=true; return ;;
	tests/check-docs.py) docs=true; return ;;
	tests/go-test.sh | tests/test-shards.py | tests/test-changed.sh | tests/test-changed-test.sh | \
	tests/test-stress.sh | tests/verify.py | tests/verify-test.py | tests/local-cpu.sh | \
	tests/e2e-schedule-test.sh | tests/e2e-env-test.sh)
		infra=true; return ;;
	tests/e2e-env.sh | tests/e2e-stop.py)
		infra=true; full=true; return ;;
	tests/fake_rpc.py)
		for d in internal/daemon internal/daemon/backend/pi internal/daemon/backend/pi/runtime cmd/mogud; do
			has_go "$d" && add_pkg "$d" "$f"
		done
		return ;;
	tests/fake_codex_app_server.py)
		for d in internal/daemon internal/daemon/backend/codex internal/daemon/backend/codex/rpc cmd/mogud; do
			has_go "$d" && add_pkg "$d" "$f"
		done
		return ;;
	examples/plugins/*.lua)
		docs=true
		add_pkg internal/daemon/plugin "$f"
		# The daemon wire tests also load these examples at runtime.
		for file in internal/daemon/{plugin*,tool_usage_example}_test.go; do
			[[ -f $file ]] && add_pkg internal/daemon "$file"
		done
		return ;;
	internal/proto/proto.go | internal/proto/routes.go | internal/proto/pairing.go)
		docs=true
		web_readers[tests/contract.test.ts]=1 ;;
	internal/view/*.go)
		if [[ $f != *_test.go ]]; then web_readers[tests/contract.test.ts]=1; fi ;;
	internal/daemon/backend/*.go)
		# The Web guard derives backend names from top-level factory filenames.
		if [[ ${f%/*} == internal/daemon/backend && $f != *_test.go ]]; then
			web_readers[tests/backend-boundary.test.ts]=1
		fi ;;
	web/e2e/* | web/scripts/e2e*.sh)
		classify_web_e2e "$f"
		return ;;
	web/*)
		classify_web_e2e "$f"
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
		add_e2e e2e/transcript.spec.mjs
		web=all; return ;;
	tests/multi-backend/trace/mixed.json)
		# Shared by the daemon, TUI and web/tests/client-trace.test.ts.
		has_go internal/daemon && add_pkg internal/daemon "$f"
		has_go internal/tui && add_pkg internal/tui "$f"
		web_readers[tests/client-trace.test.ts]=1
		return ;;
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

# Expand directly changed Go packages to transitive reverse dependents with tests.
expand_revdeps() {
	local module list
	module=$(awk '$1 == "module" {print $2; exit}' go.mod)
	[[ -n $module ]] || return 0
	list=$(go list -f '{{.ImportPath}}{{"\t"}}{{len .TestGoFiles}} {{len .XTestGoFiles}}{{"\t"}}{{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}' ./... 2>/dev/null) || return 0
	python3 -I -c '
import sys
from collections import defaultdict, deque

module = sys.argv[1]
seeds = {module + "/" + p.removeprefix("./") for p in sys.argv[2:]}
rdeps = defaultdict(set)
has_tests = {}
for line in sys.stdin:
    parts = line.rstrip("\n").split("\t")
    if len(parts) < 3:
        continue
    pkg, counts, deps = parts[0], parts[1].split(), parts[2].split()
    has_tests[pkg] = any(int(c) > 0 for c in counts)
    for dep in deps:
        if dep == module or dep.startswith(module + "/"):
            rdeps[dep].add(pkg)

seen = set(seeds)
q = deque(seeds)
extra = []
while q:
    cur = q.popleft()
    for dep in sorted(rdeps.get(cur, ())):
        if dep in seen:
            continue
        seen.add(dep)
        q.append(dep)
        if has_tests.get(dep) and dep.startswith(module + "/"):
            extra.append("./" + dep[len(module) + 1:])
for p in sorted(extra):
    print(p)
' "$module" "$@" <<<"$list"
}

base_ref=${BASE:-}
if [[ -n $base_ref ]]; then
	diff_base=$(git merge-base "$base_ref" HEAD) || { echo "test-changed: cannot resolve BASE=$base_ref" >&2; exit 2; }
	base_label="$base_ref (${diff_base:0:7})"
elif git rev-parse --verify -q HEAD >/dev/null; then
	diff_base=HEAD
	base_label=HEAD
else
	diff_base=''
	base_label=''
fi

if [[ -z $diff_base ]]; then
	echo 'test-changed: no HEAD commit; running every Go package.'
	full=true
else
	{
		git diff --name-only --no-renames -z "$diff_base" -- &&
		git ls-files -z --others --exclude-standard
	} | while IFS= read -r -d '' f; do classify "$f"; done
fi

if ((${#web_readers[@]})); then
	if [[ -n $web ]]; then web=all; else web=readers; fi
fi
if ! $full && ! $docs && ! $infra && [[ -z $web ]] && ((${#pkgs[@]} == 0 && ${#e2e_specs[@]} == 0)); then
	if [[ -z $base_ref ]]; then
		echo 'test-changed: no changes against HEAD (use BASE=main to include committed branch changes).'
	else
		echo "test-changed: no matching checks for changes against $base_label."
	fi
	exit 0
fi

revdeps=()
if ! $fast && ! $full && ((${#pkgs[@]} > 0)) && [[ -f go.mod && ${MOGU_SKIP_REVDEPS:-} != 1 ]]; then
	mapfile -t revdeps < <(expand_revdeps "${pkgs[@]}")
	if ((${#revdeps[@]})); then
		pkgs+=("${revdeps[@]}")
	fi
fi

if $fast; then
	echo "test-fast: Go mode $mode against ${base_label:-working tree}; focused tests only (no reverse deps or browser E2E)."
else
	echo "test-changed: Go mode $mode against ${base_label:-working tree}; reverse Go deps enabled."
fi

status=0
if $docs && [[ -f tests/check-docs.py ]]; then
	echo 'Docs: python3 tests/check-docs.py'
	python3 tests/check-docs.py || status=$?
fi

if $infra; then
	if $fast; then
		echo 'Infra: test runner/sandbox changed; run make test-infra when done.'
	else
		echo 'Infra: make test-infra'
		make test-infra || status=$?
	fi
fi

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
	echo 'Go: shared or uncertain change (go.mod, sandbox, removed package); running every package.'
	bash tests/go-test.sh "$mode" || status=$?
elif ((${#pkgs[@]})); then
	if ((${#revdeps[@]})); then
		echo "Go: ${pkgs[*]} (includes ${#revdeps[@]} reverse-dependent package(s))"
	else
		echo "Go: ${pkgs[*]}"
	fi
	bash tests/go-test.sh "$mode" "${pkgs[@]}" || status=$?
elif ((${#focused[@]} == 0)); then
	echo 'Go: no changed packages.'
fi

if [[ -n $web ]]; then
	if [[ ! -d web/node_modules ]]; then
		echo 'Web: web/node_modules is missing; run (cd web && npm ci) first.' >&2
		exit 1
	fi
	(
		cd web
		unit=(npm test)
		if [[ $web == readers ]]; then
			unit+=(-- "${!web_readers[@]}")
		elif [[ $web != all ]]; then
			echo "Web (focused): vitest related ${web_files[*]}"
			out=$(node_modules/.bin/vitest related --run "${web_files[@]}" 2>&1) || {
				rc=$?
				printf '%s\n' "$out" >&2
				exit "$rc"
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
				exit 0
			fi
		fi
		echo "Web: ${unit[*]}"
		"${unit[@]}"
	) || status=$?
fi

if ((${#e2e_specs[@]})); then
	mapfile -t sorted_e2e < <(printf '%s\n' "${!e2e_specs[@]}" | sort)
	if ! $fast && $run_e2e; then
		if [[ ! -d web/node_modules ]]; then
			echo 'Web E2E: web/node_modules is missing; run (cd web && npm ci) first.' >&2
			exit 1
		fi
		isolated=() shared=()
		for spec in "${sorted_e2e[@]}"; do
			case ${spec##*/} in
			context.spec.mjs | codex-live.spec.mjs | multi-backend.spec.mjs) isolated+=("$spec") ;;
			*) shared+=("$spec") ;;
			esac
		done
		for spec in "${isolated[@]}"; do
			echo "Web E2E: $spec"
			(cd web && MOGU_E2E_SHOTS=0 npm run e2e -- "$spec") || status=$?
		done
		if ((${#shared[@]})); then
			echo "Web E2E: ${shared[*]}"
			(cd web && MOGU_E2E_SHOTS=0 npm run e2e -- "${shared[@]}") || status=$?
		fi
	else
		echo "Web E2E (suggested): (cd web && MOGU_E2E_SHOTS=0 npm run e2e -- ${sorted_e2e[*]})"
	fi
fi

exit "$status"
