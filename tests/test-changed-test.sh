#!/usr/bin/env bash
# Exercise tests/test-changed.sh end-to-end with real Git + real test-plan.py and inert runners.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
[[ $HOME == /tmp/mogu-e2e.??????/home ]]
REAL_PYTHON=$(command -v python3)
cd "$HOME"
git init -q
mkdir -p tests/multi-backend/trace tests/fixtures examples/plugins cmd/mogud/assets \
	internal/{daemon/plugin,daemon/backend/native,daemon/backend/pi/runtime,daemon/backend/codex/rpc,filematch,proto,view,tui,archtest} \
	web/{node_modules/.bin,src/features/sidebar,src/features/composer,src/styles,tests,e2e,scripts}
cp "$MOGU_SRC/tests/test-changed.sh" "$MOGU_SRC/tests/test-plan.py" tests/
touch cmd/mogud/main.go \
	internal/{daemon/plugin,filematch,proto,view,tui,daemon/backend/pi,daemon/backend/pi/runtime,daemon/backend/codex,daemon/backend/codex/rpc}/pkg.go \
	tests/check-docs.py web/e2e/{archive,sidebar,mobile-nav,worktrees,context,composer,mobile-composer,multi-backend,smoke,themes,transcript}.spec.mjs
printf 'package archtest\nimport "testing"\nfunc TestArch(t *testing.T) {}\n' > internal/archtest/deps_test.go
printf 'package daemon\nimport "testing"\nfunc TestActions(t *testing.T) {}\n' > internal/daemon/plugin_presentation_wire_test.go
printf 'package tui\nimport "testing"\nfunc TestViewport(t *testing.T) {}\n' > internal/tui/viewport_test.go
export MOGU_PLAN_PYTHON="$REAL_PYTHON"
export PATH="$HOME:$PATH" calls="$MOGU_E2E/calls"
cat > tests/go-test.sh <<'EOF'
#!/usr/bin/env bash
echo "go $*${RUN:+ RUN=$RUN}${MOGU_TEST_CACHE:+ CACHE=$MOGU_TEST_CACHE}${MOGU_GO_VET:+ VET=$MOGU_GO_VET}" >> "$calls"
exit "${go_exit:-0}"
EOF
chmod +x tests/go-test.sh
printf '%s\n' 'echo "infra" >> "$calls"' > tests/test-infra.sh
printf '%s\n' 'echo "first-run" >> "$calls"' > tests/first-run.sh
chmod +x tests/test-infra.sh tests/first-run.sh
cat > gofmt <<'EOF'
#!/bin/sh
exit 0
EOF
chmod +x gofmt
cat > npm <<'EOF'
#!/bin/sh
echo "${0##*/} $*${MOGU_BOUNDARY_FILES:+ BOUNDARY=$(printf '%s' "$MOGU_BOUNDARY_FILES" | tr '\n' ',')}${MOGU_PREBUILT_WEB_DIST:+ PREBUILT_DIST=1}" >> "$calls"
if [ "${0##*/}" = vitest ]; then echo "${related:-matched}"; fi
if [ "$1 $2" = "run build" ]; then mkdir -p dist; : > dist/index.html; fi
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

# Pure allowlisted package uses MOGU_TEST_CACHE=1 in non-race incremental mode.
check 'go test ./internal/filematch CACHE=1
go test ./internal/archtest' internal/filematch/extra.go

# Protocol routes -> docs, Go, Web contract, E2E.
E2E=0 check 'python3 tests/check-docs.py
go test ./internal/archtest ./internal/proto
npm test -- tests/contract.test.ts' internal/proto/routes.go

# Backend factory -> Go + FULL backend-boundary guard (no MOGU_BOUNDARY_FILES!) + smoke E2E.
check 'go test ./internal/archtest ./internal/daemon/backend
npm test -- tests/backend-boundary.test.ts
npm run e2e -- e2e/smoke.spec.mjs' internal/daemon/backend/fixture.go

# Fixtures -> targeted Go packages + targeted Web + E2E.
check 'go test ./internal/archtest ./internal/daemon ./internal/tui
npm test -- tests/client-trace.test.ts' tests/multi-backend/trace/mixed.json

check 'go test ./internal/archtest ./internal/tui
npm test -- tests/transcript-contract.test.ts
npm run e2e -- e2e/transcript.spec.mjs' tests/fixtures/transcript.json

# Web tests & source (fallback vitest related + scoped guards without themes.test.ts + MOGU_BOUNDARY_FILES + fine E2E).
check 'npm test -- tests/markdown.test.ts
npm run typecheck' web/tests/markdown.test.ts
check 'npm test -- src/guard.test.ts
npm run typecheck' web/src/guard.test.ts
check 'vitest related --run src/features/sidebar/new.ts
npm test -- tests/backend-boundary.test.ts tests/security.test.ts BOUNDARY=src/features/sidebar/new.ts
npm run typecheck
npm run e2e -- e2e/mobile-nav.spec.mjs e2e/sidebar.spec.mjs' web/src/features/sidebar/new.ts

# Single-boot web/scripts/vitest-changed.mjs is preferred when present.
mkdir -p "$MOGU_E2E/nodebin"
cat > "$MOGU_E2E/nodebin/node" <<'EOF'
#!/bin/sh
echo "node $*${MOGU_BOUNDARY_FILES:+ BOUNDARY=$(printf '%s' "$MOGU_BOUNDARY_FILES" | tr '\n' ',')}" >> "$calls"
EOF
chmod +x "$MOGU_E2E/nodebin/node"
git checkout -qb single-boot
printf 'console.log("stub");\n' > web/scripts/vitest-changed.mjs
git add web/scripts/vitest-changed.mjs
git -c user.name=fixture -c user.email=fixture@example.invalid commit -qm 'add vitest-changed'
PATH="$MOGU_E2E/nodebin:$PATH" check 'node scripts/vitest-changed.mjs --related src/features/sidebar/sb.ts --extra tests/backend-boundary.test.ts tests/security.test.ts BOUNDARY=src/features/sidebar/sb.ts
npm run typecheck
npm run e2e -- e2e/mobile-nav.spec.mjs e2e/sidebar.spec.mjs' web/src/features/sidebar/sb.ts
git checkout -q master
git branch -qD single-boot

# Empty vitest related falls back conservatively to full npm test.
related='No affected test files found' E2E=0 check 'vitest related --run src/new.ts
npm test
npm run typecheck' web/src/new.ts

# Failing vitest related returns its exit code without retrying.
result=7 E2E=0 check 'vitest related --run src/bad.ts' web/src/bad.ts

# CSS edit skips vitest related and typecheck, runs scoped theme/boundary guards + themes E2E.
check 'npm test -- tests/backend-boundary.test.ts tests/themes.test.ts BOUNDARY=src/styles/extra.css
npm run e2e -- e2e/themes.spec.mjs' web/src/styles/extra.css

# Fine-grained composer ContextDialog maps ONLY to context.spec.mjs!
check 'vitest related --run src/features/composer/ContextDialog.vue
npm test -- tests/backend-boundary.test.ts tests/security.test.ts BOUNDARY=src/features/composer/ContextDialog.vue
npm run typecheck
npm run e2e -- e2e/context.spec.mjs' web/src/features/composer/ContextDialog.vue

# Fake backends trigger expected Go consumers + first-run + E2E.
check 'go test ./cmd/mogud ./internal/archtest ./internal/daemon ./internal/daemon/backend/pi ./internal/daemon/backend/pi/runtime
first-run
npm run e2e -- e2e/smoke.spec.mjs' tests/fake_rpc.py

# --only web,e2e --ci-web-build passes MOGU_PREBUILT_WEB_DIST from npm run build to E2E!
touch web/src/features/sidebar/ci.ts
: > "$calls"
bash tests/test-changed.sh --only web,e2e --ci-web-build > "$MOGU_E2E/ci.log" 2>&1 || fail=1
rm -rf web/src/features/sidebar/ci.ts web/dist
if ! diff -u <(printf '%s\n' \
	'vitest related --run src/features/sidebar/ci.ts' \
	'npm test -- tests/backend-boundary.test.ts tests/security.test.ts BOUNDARY=src/features/sidebar/ci.ts' \
	'npm run build' \
	'npm run e2e -- e2e/mobile-nav.spec.mjs e2e/sidebar.spec.mjs PREBUILT_DIST=1') "$calls"; then
	echo "--only web,e2e --ci-web-build failed" >&2
	cat "$MOGU_E2E/ci.log" >&2
	fail=1
fi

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
