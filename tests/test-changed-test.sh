#!/usr/bin/env bash
# Exercise real Git selection with inert Go and Web runners.
set -euo pipefail
source "$(dirname "$0")/e2e-env.sh"
[[ $HOME == /tmp/mogu-e2e.??????/home ]]
cd "$HOME"
git init -q
mkdir -p tests/multi-backend/trace tests/fixtures examples/plugins cmd/mogud/assets internal/{daemon/plugin,daemon/backend/native,proto,view} web/{node_modules/.bin,src,tests}
cp "$MOGU_SRC/tests/test-changed.sh" tests/
touch cmd/mogud/main.go internal/{daemon/plugin,proto,view}/pkg.go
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

check 'go test ./internal/daemon ^(TestActions|TestUsage)$
go test ./internal/daemon/plugin' examples/plugins/todo.lua
mode='' check 'go test ./internal/daemon/plugin ./internal/daemon' examples/plugins/worker.lua
check 'go test ./internal/proto
npm test -- tests/contract.test.ts' internal/proto/routes.go
mode='' check 'go test ./internal/view
npm test -- tests/contract.test.ts' internal/view/view.go
check 'go test ./internal/daemon/backend
npm test -- tests/backend-boundary.test.ts' internal/daemon/backend/fixture.go
check 'go test ./internal/daemon/backend/native' internal/daemon/backend/native/client.go cmd/mogud/assets/AGENTS.md
check 'go test ./internal/proto
npm test' internal/proto/proto.go web/src/markdown.ts
check 'go test
npm test' tests/multi-backend/trace/mixed.json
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
exit "$fail"
