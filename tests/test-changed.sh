#!/usr/bin/env bash
# make test-changed [JOBS=2] [RUN=Compact]
# Quick check for everyday edits: tests the Go packages whose files changed
# against HEAD (staged, unstaged and untracked, not ignored), and runs the
# Web unit tests when web/ changed. Packages that only import a changed
# package are not tested, and race and browser tests do not run. Use
# make test, make test-race and npm run e2e before merging.
set -euo pipefail
cd "$(dirname "$0")/.."
unset PKG # the package list below replaces it

full=false web=false
declare -A seen=()
pkgs=()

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
	web/*) web=true; return ;;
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
	[[ -n ${seen[$d]:-} ]] && return
	seen[$d]=1
	pkgs+=("./$d")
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

echo 'test-changed: only directly changed packages; dependents, -race and browser E2E are not run.'
status=0
if $full; then
	echo 'Go: shared or uncertain change (go.mod, tests/, removed package); running every package.'
	bash tests/go-test.sh test || status=$?
elif ((${#pkgs[@]})); then
	echo "Go: ${pkgs[*]}"
	bash tests/go-test.sh test "${pkgs[@]}" || status=$?
else
	echo 'Go: no changed packages.'
fi

if $web; then
	echo 'Web: npm test (unit tests only).'
	if [[ ! -d web/node_modules ]]; then
		echo 'Web: web/node_modules is missing; run (cd web && npm ci) first.' >&2
		status=1
	else
		(cd web && npm test) || status=$?
	fi
fi
exit "$status"
