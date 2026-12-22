#!/usr/bin/env bash
# Exercise real Git selection with inert Go, Docs, Infra and Web runners.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
[[ $HOME == /tmp/mogu-e2e.??????/home ]]
cd "$HOME"
git init -q
mkdir -p tests/multi-backend/trace tests/fixtures examples/plugins cmd/mogud/assets \
	internal/{daemon/plugin,daemon/backend/native,daemon/backend/pi/runtime,daemon/backend/codex/rpc,proto,view,tui} \
	web/{node_modules/.bin,src/features/sidebar,tests,e2e,scripts}
cp "$MOGU_SRC/tests/test-changed.sh" tests/
touch cmd/mogud/main.go internal/{daemon/plugin,proto,view,tui,daemon/backend/pi,daemon/backend/pi/runtime,daemon/backend/codex,daemon/backend/codex/rpc}/pkg.go \
	tests/check-docs.py web/e2e/sidebar.spec.mjs
printf 'func TestActions(t *testing.T) {}\n' > internal/daemon/plugin_presentation_wire_test.go
printf 'func TestUsage(t *testing.T) {}\n' > internal/daemon/tool_usage_example_test.go
export PATH="$HOME:$PATH" calls="$MOGU_E2E/calls"
printf '%s\n' 'echo "go $*${RUN:+ $RUN}" >> "$calls"' > tests/go-test.sh
cat > npm <<'EOF'
#!/bin/sh
echo "${0##*/} $*" >> "$calls"
if [ "${0##*/}" = vitest ]; then echo "${related:-matched}"; fi
exit "${result:-0}"
EOF
chmod +x npm
ln npm web/node_modules/.bin/vitest
cat > python3 <<'EOF'
#!/bin/sh
echo "python3 $*" >> "$calls"
EOF
chmod +x python3
cat > make <<'EOF'
#!/bin/sh
echo "make $*" >> "$calls"
EOF
chmod +x make
git add .
git -c user.name=fixture -c user.email=fixture@example.invalid commit -qm fixture

fail=0
mode=--fast
check() {
	local expected=$1 rc=0
	shift
	touch "$@"
	: > "$calls"
	bash tests/test-changed.sh "$mode" > "$MOGU_E2E/selection.log" 2>&1 || rc=$?
	rm -- "$@"
	if ! diff -u <(printf '%s\n' "$expected") "$calls" || [[ $rc != "${result:-0}" ]]; then
		echo "selection for $* (exit $rc)" >&2
		tail "$MOGU_E2E/selection.log" >&2
		fail=1
	fi
}

check 'python3 tests/check-docs.py
go test ./internal/daemon ^(TestActions|TestUsage)$
go test ./internal/daemon/plugin' examples/plugins/todo.lua
mode='' check 'python3 tests/check-docs.py
go test ./internal/daemon/plugin ./internal/daemon' examples/plugins/worker.lua
check 'python3 tests/check-docs.py
go test ./internal/proto
npm test -- tests/contract.test.ts' internal/proto/routes.go
mode='' check 'go test ./internal/view
npm test -- tests/contract.test.ts' internal/view/view.go
check 'go test ./internal/daemon/backend
npm test -- tests/backend-boundary.test.ts' internal/daemon/backend/fixture.go
check 'python3 tests/check-docs.py
go test ./internal/daemon/backend/native' internal/daemon/backend/native/client.go cmd/mogud/assets/AGENTS.md
check 'python3 tests/check-docs.py
go test ./internal/proto
npm test' internal/proto/proto.go web/src/markdown.ts
check 'go test ./internal/daemon ./internal/tui
npm test -- tests/client-trace.test.ts' tests/multi-backend/trace/mixed.json
check 'go test ./internal/tui
npm test' tests/fixtures/transcript.json
check 'vitest related --run tests/markdown.test.ts' web/tests/markdown.test.ts
check 'vitest related --run src/guard.test.ts
npm test -- tests/themes.test.ts' web/src/guard.test.ts
check 'vitest related --run src/guard.test.ts tests/themes.test.ts' web/src/guard.test.ts web/tests/themes.test.ts
check 'vitest related --run src/markdown.ts
npm test -- tests/security.test.ts tests/backend-boundary.test.ts tests/themes.test.ts' web/src/markdown.ts
related='No affected test files found' check 'vitest related --run src/new.ts
npm test' web/src/new.ts
result=7 check 'vitest related --run src/bad.ts' web/src/bad.ts
check 'npm test' web/src/markdown.ts web/tests/markdown.test.ts

# Docs-only and test-runner changes avoid running the full Go suite.
mode='' check 'python3 tests/check-docs.py' README.md
mode='' check 'make test-infra' tests/verify.py
mode='' check 'go test ./internal/daemon ./internal/daemon/backend/pi ./internal/daemon/backend/pi/runtime ./cmd/mogud' tests/fake_rpc.py
mode='' check 'go test ./internal/daemon ./internal/daemon/backend/codex ./internal/daemon/backend/codex/rpc ./cmd/mogud' tests/fake_codex_app_server.py
mode='' E2E=1 check 'npm run e2e -- e2e/new-case.spec.mjs' web/e2e/new-case.spec.mjs
mode='' E2E=1 check 'npm test
npm run e2e -- e2e/mobile-nav.spec.mjs e2e/sidebar.spec.mjs' web/src/features/sidebar/new.ts

# BASE=<ref> picks up committed changes on a branch when the working tree is clean.
git checkout -qb feature
echo 'docs change' > GUIDE.md
git add GUIDE.md
git -c user.name=fixture -c user.email=fixture@example.invalid commit -qm 'docs commit'
: > "$calls"
BASE=master bash tests/test-changed.sh > "$MOGU_E2E/selection.log" 2>&1 || fail=1
if ! diff -u <(printf '%s\n' 'python3 tests/check-docs.py') "$calls"; then
	echo "BASE selection failed" >&2
	fail=1
fi
git checkout -q master

# Real Go reverse-dependency expansion on a tiny module.
rev="$MOGU_E2E/rev"
mkdir -p "$rev/tests" "$rev/a" "$rev/b" "$rev/c"
cp "$MOGU_SRC/tests/test-changed.sh" "$rev/tests/"
printf '%s\n' 'echo "go $*" >> "$calls"' > "$rev/tests/go-test.sh"
printf 'module example.invalid/rev\n\ngo 1.26\n' > "$rev/go.mod"
printf 'package a\nfunc A() int { return 1 }\n' > "$rev/a/a.go"
printf 'package b\nimport "example.invalid/rev/a"\nfunc B() int { return a.A() }\n' > "$rev/b/b.go"
printf 'package b\nimport "testing"\nfunc TestB(t *testing.T) { _ = B() }\n' > "$rev/b/b_test.go"
printf 'package c\nfunc C() int { return 2 }\n' > "$rev/c/c.go"
printf 'package c\nimport "testing"\nfunc TestC(t *testing.T) { _ = C() }\n' > "$rev/c/c_test.go"
(
	cd "$rev"
	git init -q
	git add .
	git -c user.name=fixture -c user.email=fixture@example.invalid commit -qm init
	echo '// change' >> a/a.go
	: > "$calls"
	# Use real python3 and go for the import graph walk.
	PATH="${PATH#"$HOME":}" bash tests/test-changed.sh > "$MOGU_E2E/rev.log" 2>&1
) || fail=1
if ! diff -u <(printf '%s\n' 'go test ./a ./b') "$calls"; then
	echo "reverse-dep expansion failed" >&2
	cat "$MOGU_E2E/rev.log" >&2
	fail=1
fi

exit "$fail"
