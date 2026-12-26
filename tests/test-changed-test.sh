#!/usr/bin/env bash
# Exercise tests/test-changed.sh end-to-end with real Git + real test-plan.py and inert runners.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
[[ $HOME == /tmp/mogu-e2e.??????/home ]]
REAL_PYTHON=$(command -v python3)
cd "$HOME"
git init -q
mkdir -p tests/multi-backend/trace tests/fixtures examples/plugins cmd/mogud/assets \
	internal/{daemon/plugin,daemon/backend/native,daemon/backend/pi/runtime,daemon/backend/codex/rpc,proto,view,tui,archtest} \
	web/{node_modules/.bin,src/features/sidebar,src/features/composer,src/styles,tests,e2e,scripts}
cp "$MOGU_SRC/tests/test-changed.sh" "$MOGU_SRC/tests/test-plan.py" tests/
mkdir -p tests/internal/gofocus
cp "$MOGU_SRC/tests/internal/gofocus/main.go" tests/internal/gofocus/
touch cmd/mogud/main.go \
	internal/{daemon/plugin,proto,view,tui,daemon/backend/pi,daemon/backend/pi/runtime,daemon/backend/codex,daemon/backend/codex/rpc}/pkg.go \
	tests/check-docs.py web/e2e/{archive,sidebar,sidebar-history,mobile-nav,worktrees,context,composer,mobile-composer,multi-backend,smoke,themes,transcript,queue}.spec.mjs
printf 'package archtest\nimport "testing"\nfunc TestArch(t *testing.T) {}\n' > internal/archtest/deps_test.go
printf 'package daemon\nimport "testing"\nfunc TestActions(t *testing.T) {}\n' > internal/daemon/plugin_presentation_wire_test.go
printf 'package tui\nimport "testing"\nfunc TestViewport(t *testing.T) {}\n' > internal/tui/viewport_test.go
export MOGU_PLAN_PYTHON="$REAL_PYTHON"
export PATH="$HOME:$PATH" calls="$MOGU_E2E/calls"
cat > tests/go-test.sh <<'EOF'
#!/usr/bin/env bash
echo "go $*${RUN:+ $RUN}" >> "$calls"
exit "${go_exit:-0}"
EOF
chmod +x tests/go-test.sh
printf '%s\n' 'echo "infra" >> "$calls"' > tests/test-infra.sh
printf '%s\n' 'echo "first-run" >> "$calls"' > tests/first-run.sh
chmod +x tests/test-infra.sh tests/first-run.sh
cat > npm <<'EOF'
#!/bin/sh
echo "${0##*/} $*" >> "$calls"
if [ "${0##*/}" = vitest ]; then echo "${related:-matched}"; fi
if [ -n "${fail_command:-}" ] && [ "$fail_command" != "${0##*/} $*" ]; then exit 0; fi
exit "${result:-0}"
EOF
chmod +x npm
ln npm web/node_modules/.bin/vitest
cat > python3 <<'EOF'
#!/bin/sh
echo "python3 $*" >> "$calls"
EOF
chmod +x python3
git add .
git -c user.name=fixture -c user.email=fixture@example.invalid commit -qm fixture

fail=0
check() {
	local expected=$1 rc=0
	shift
	touch "$@"
	: > "$calls"
	bash tests/test-changed.sh > "$MOGU_E2E/selection.log" 2>&1 || rc=$?
	rm -- "$@"
	if ! diff -u <(printf '%s\n' "$expected") "$calls" || [[ $rc != "${result:-0}" ]]; then
		echo "selection for $* (exit $rc)" >&2
		tail -n 30 "$MOGU_E2E/selection.log" >&2
		fail=1
	fi
}

# PLAN=1 prints the plan and executes zero runners.
touch README.md
: > "$calls"
PLAN=1 bash tests/test-changed.sh > "$MOGU_E2E/plan.log" 2>&1 || fail=1
rm README.md
if [[ -s $calls ]] || ! grep -q 'Selected checks:' "$MOGU_E2E/plan.log" || ! grep -q 'changed README.md' "$MOGU_E2E/plan.log"; then
	echo "PLAN=1 failed" >&2
	cat "$MOGU_E2E/plan.log" >&2
	fail=1
fi

# A supported body-only edit goes through the case selector exactly once;
# a failing test must never be retried by the change runner.
printf 'package daemon\nimport "testing"\nfunc TestActions(t *testing.T) { t.Log(1) }\n' > internal/daemon/plugin_presentation_wire_test.go
: > "$calls"
rc=0
go_exit=7 bash tests/test-changed.sh > "$MOGU_E2E/focus.log" 2>&1 || rc=$?
if [[ $rc != 7 ]] || ! diff -u <(printf '%s\n' 'go test --focus ./internal/daemon TestActions') "$calls"; then
	echo 'Go focus or error propagation failed' >&2
	fail=1
fi
git restore internal/daemon/plugin_presentation_wire_test.go

# Docs only and infra only.
check 'python3 tests/check-docs.py' README.md
check 'infra' tests/verify.py

# Example plugin: docs + daemon & plugin packages + E2E.
check 'python3 tests/check-docs.py
go test ./internal/archtest ./internal/daemon ./internal/daemon/plugin
npm run e2e -- e2e/context.spec.mjs' examples/plugins/context.lua

# E2E=0 skips browser E2E cleanly.
E2E=0 check 'python3 tests/check-docs.py
go test ./internal/archtest ./internal/daemon ./internal/daemon/plugin' examples/plugins/context.lua

# Protocol routes -> docs, Go, Web contract, E2E.
E2E=0 check 'python3 tests/check-docs.py
go test ./internal/archtest ./internal/proto
npm test -- tests/contract.test.ts' internal/proto/routes.go

# Backend factory -> Go + backend-boundary guard + smoke E2E.
check 'go test ./internal/archtest ./internal/daemon/backend
npm test -- tests/backend-boundary.test.ts
npm run e2e -- e2e/smoke.spec.mjs' internal/daemon/backend/fixture.go

# Fixtures -> targeted Go packages + targeted Web + E2E.
check 'go test ./internal/archtest ./internal/daemon ./internal/tui
npm test -- tests/client-trace.test.ts' tests/multi-backend/trace/mixed.json

check 'go test ./internal/archtest ./internal/tui
npm test -- tests/transcript-contract.test.ts
npm run e2e -- e2e/transcript.spec.mjs' tests/fixtures/transcript.json

# Web tests & source (vitest related + guards + typecheck + E2E).
check 'npm test -- tests/markdown.test.ts
npm run typecheck' web/tests/markdown.test.ts
check 'npm test -- src/guard.test.ts tests/themes.test.ts
npm run typecheck' web/src/guard.test.ts
check 'vitest related --run src/features/sidebar/new.ts
npm test -- tests/backend-boundary.test.ts tests/security.test.ts tests/themes.test.ts
npm run typecheck
npm run e2e -- e2e/archive.spec.mjs e2e/mobile-nav.spec.mjs e2e/sidebar-history.spec.mjs e2e/sidebar.spec.mjs e2e/worktrees.spec.mjs' web/src/features/sidebar/new.ts

# Empty vitest related falls back conservatively to full npm test.
related='No affected test files found' E2E=0 check 'vitest related --run src/new.ts
npm test
npm run typecheck' web/src/new.ts

# Failing vitest related returns its exit code without retrying.
result=7 E2E=0 check 'vitest related --run src/bad.ts' web/src/bad.ts

# A successful subsequent typecheck must not mask a failing test command.
fail_command='npm test' result=8 E2E=0 check 'npm test' web/vite.config.ts
fail_command='npm test' result=8 related='No affected test files found' E2E=0 check 'vitest related --run src/new.ts
npm test' web/src/new.ts
fail_command='npm test -- tests/backend-boundary.test.ts tests/security.test.ts tests/themes.test.ts' result=8 E2E=0 check 'vitest related --run src/new.ts
npm test -- tests/backend-boundary.test.ts tests/security.test.ts tests/themes.test.ts' web/src/new.ts
fail_command='npm test -- tests/markdown.test.ts' result=8 E2E=0 check 'npm test -- tests/markdown.test.ts' web/tests/markdown.test.ts

# CSS edit skips vitest related and typecheck, runs theme/boundary guards + themes E2E.
check 'npm test -- tests/backend-boundary.test.ts tests/themes.test.ts
npm run e2e -- e2e/themes.spec.mjs' web/src/styles/extra.css

# A leaf uses only its own flow; an unknown sibling still inherits all composer flows.
check 'vitest related --run src/features/composer/ContextDialog.vue
npm test -- tests/backend-boundary.test.ts tests/security.test.ts tests/themes.test.ts
npm run typecheck
npm run e2e -- e2e/context.spec.mjs' web/src/features/composer/ContextDialog.vue
check 'vitest related --run src/features/composer/New.vue
npm test -- tests/backend-boundary.test.ts tests/security.test.ts tests/themes.test.ts
npm run typecheck
npm run e2e -- e2e/composer.spec.mjs e2e/context.spec.mjs e2e/mobile-composer.spec.mjs e2e/multi-backend.spec.mjs e2e/queue.spec.mjs' web/src/features/composer/New.vue

# Fake backends trigger expected Go consumers + first-run + E2E.
check 'go test ./cmd/mogud ./internal/archtest ./internal/daemon ./internal/daemon/backend/pi ./internal/daemon/backend/pi/runtime
first-run
npm run e2e -- e2e/smoke.spec.mjs' tests/fake_rpc.py

# --only and --ci-web-build filter scopes cleanly for CI jobs.
touch web/src/features/sidebar/ci.ts
: > "$calls"
bash tests/test-changed.sh --only web --ci-web-build > "$MOGU_E2E/ci.log" 2>&1 || fail=1
rm web/src/features/sidebar/ci.ts
if ! diff -u <(printf '%s\n' \
	'vitest related --run src/features/sidebar/ci.ts' \
	'npm test -- tests/backend-boundary.test.ts tests/security.test.ts tests/themes.test.ts' \
	'npm run build') "$calls"; then
	echo "--only web --ci-web-build failed" >&2
	cat "$MOGU_E2E/ci.log" >&2
	fail=1
fi

# With both CI scopes, typecheck and build only once inside the E2E sandbox.
touch web/src/features/sidebar/ci.ts
: > "$calls"
bash tests/test-changed.sh --only web,e2e --ci-web-build > "$MOGU_E2E/ci.log" 2>&1 || fail=1
rm web/src/features/sidebar/ci.ts
diff -u <(printf '%s\n' \
	'vitest related --run src/features/sidebar/ci.ts' \
	'npm test -- tests/backend-boundary.test.ts tests/security.test.ts tests/themes.test.ts' \
	'npm run e2e -- --build e2e/archive.spec.mjs e2e/mobile-nav.spec.mjs e2e/sidebar-history.spec.mjs e2e/sidebar.spec.mjs e2e/worktrees.spec.mjs') "$calls" || fail=1

# BASE=<ref> picks up committed branch changes when the working tree is clean.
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

exit "$fail"
