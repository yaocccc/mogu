#!/usr/bin/env bash
# make test-changed or make test-fast [JOBS=2] [RUN=Compact] [RACE=1]
# make test-fast: --fast narrows each package to the top-level tests in its
# changed _test.go files and in x_test.go beside each changed x.go. Packages
# with anything less certain (resources, deleted files, helper-only test
# files, no sibling test) run whole. Web runs vitest related for changed
# web/src files, falling back to all unit tests. A user RUN disables this.
# Quick check for everyday edits: tests the Go packages whose files changed
# against HEAD (staged, unstaged and untracked, not ignored), and runs the
# Web unit tests when web/ changed. Packages that only import a changed
# package are not tested. RACE=1 switches Go to -race. No browser tests. Use
# make test, make test-race and npm run e2e before merging.
set -euo pipefail
cd "$(dirname "$0")/.."
unset PKG # the package list below replaces it
case ${RACE:-} in
	'') mode=test ;;
	1) mode=test-race ;;
	*) echo 'RACE must be 1 or empty' >&2; exit 2 ;;
esac
fast=false
if [[ ${1:-} == --fast ]]; then fast=true; fi
if [[ -n ${RUN:-} ]]; then fast=false; fi

full=false web=false web_whole=false
declare -A seen=()
pkgs=()
chg_dir=() chg_file=() web_files=()

# has_go reports whether dir is a buildable package directory with Go files.
has_go() {
	local d=$1 part parts
	IFS=/ read -ra parts <<<"$d"
	for part in "${parts[@]}"; do
		[[ $part == testdata || $part == vendor || $part == [._]* ]] && return 1
	done
	compgen -G "$d/*.go" >/dev/null
}

classify() {
	local f=$1 d
	case $f in
	*.md | docs/* | LICENSE*) return ;;
	web/*)
		web=true
		if [[ -f $f && $f =~ ^web/src/.*\.(ts|vue|js)$ ]]; then web_files+=("${f#web/}"); else web_whole=true; fi
		return ;;
	go.mod | go.sum | tests/*) full=true; return ;;
	esac
	d=$(dirname -- "$f")
	# A deleted Go file whose directory no longer holds a package: something
	# may still import it, so test everything.
	if [[ $f == *.go && ! -e $f ]] && ! has_go "$d"; then
		full=true
		return
	fi
	# Resources (testdata, embedded files) belong to the nearest package.
	while [[ $d != . ]] && ! has_go "$d"; do d=$(dirname -- "$d"); done
	if [[ $d == . ]]; then
		# A Go file outside any package we can name.
		if [[ $f == *.go ]]; then full=true; fi
		return
	fi
	chg_dir+=("$d") chg_file+=("$f")
	[[ -n ${seen[$d]:-} ]] && return
	seen[$d]=1
	pkgs+=("./$d")
}

# Go ignores Testhelper and similar lowercase suffixes. Keep examples in
# the filter, but don't rely on them alone: not all have an Output comment.
tests_in() {
	sed -nE 's/^func ((Test|Fuzz|Example)([A-Z0-9_][A-Za-z0-9_]*)?)\(.*/\1/p' -- "$1" | grep -vx TestMain || :
}

# focus_pkg prints a -run pattern for package dir d, or nothing when the
# package must run whole.
focus_pkg() {
	local d=$1 i f t names=() found
	declare -A uniq=()
	for i in "${!chg_dir[@]}"; do
		[[ ${chg_dir[i]} == "$d" ]] || continue
		f=${chg_file[i]}
		# Resources, deleted files and non-Go files cannot be traced to tests.
		[[ $f == *.go && -f $f && $(dirname -- "$f") == "$d" ]] || return 0
		if [[ $f != *_test.go ]]; then f=${f%.go}_test.go; fi
		[[ -f $f ]] || return 0
		found=$(tests_in "$f")
		grep -Eq '^(Test|Fuzz)' <<<"$found" || return 0
		while IFS= read -r t; do
			[[ -n ${uniq[$t]:-} ]] || { uniq[$t]=1; names+=("$t"); }
		done <<<"$found"
	done
	((${#names[@]})) || return 0
	local IFS='|'
	echo "${names[*]}"
}

if ! git rev-parse --verify -q HEAD >/dev/null; then
	echo 'test-changed: no HEAD commit; running every Go package.'
	full=true
else
	# Keep classify's updates in this shell and propagate Git errors via pipefail.
	shopt -s lastpipe
	{
		git diff --name-only --no-renames -z HEAD -- &&
		git ls-files -z --others --exclude-standard
	} | while IFS= read -r -d '' f; do classify "$f"; done
fi

if ! $full && ((${#pkgs[@]} == 0)) && ! $web; then
	echo 'test-changed: no code changes against HEAD; nothing to test.'
	exit 0
fi

echo "test-changed: Go mode $mode; direct changes only, not dependents or browser E2E."
if $fast; then
	echo 'test-fast: focused tests only; helpers in changed test files may affect tests not run. Use make test-changed for whole packages.'
fi
status=0
focused=()
if $fast && ! $full && ((${#pkgs[@]})); then
	whole=() pattern=''
	for p in "${pkgs[@]}"; do
		names=$(focus_pkg "${p#./}")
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
		if out=$(RUN=$pattern bash tests/go-test.sh "$mode" "${focused[@]}"); then
			# Build tags and file suffixes can exclude all selected tests.
			# Fall back only for empty matches, never retry a failed run.
			while read -r result pkg details; do
				if [[ $result == '?' && $details == '[no test files]' ]]; then
					echo "Go: no buildable tests in $pkg; check build constraints." >&2
					status=1
					continue
				fi
				[[ $result == ok && $details == *'[no tests to run]'* ]] || continue
				module=$(awk '$1 == "module" {print $2; exit}' go.mod)
				echo "Go: no matching tests in $pkg; running the whole package."
				pkgs+=("./${pkg#"$module/"}")
			done <<<"$out"
		else
			status=$?
		fi
		printf '%s\n' "$out"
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

if $web; then
	if [[ ! -d web/node_modules ]]; then
		echo 'Web: web/node_modules is missing; run (cd web && npm ci) first.' >&2
		status=1
	elif $fast && ! $web_whole && ((${#web_files[@]})); then
		echo "Web (focused): vitest related ${web_files[*]}"
		if out=$(cd web && node_modules/.bin/vitest related --run "${web_files[@]}" 2>&1); then
			printf '%s\n' "$out"
			if grep -q 'No affected test files found' <<<"$out"; then
				echo 'Web: no related tests; running all unit tests.'
				(cd web && npm test) || status=$?
			fi
		else
			status=$?
			printf '%s\n' "$out" >&2
		fi
	else
		echo 'Web: npm test (unit tests only).'
		(cd web && npm test) || status=$?
	fi
fi
exit "$status"
