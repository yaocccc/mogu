#!/usr/bin/env bash
# On-demand stress and high-frequency repeat verification:
#   make test-stress
#   make test-stress PKG=./internal/daemon RUN=TestWithdrawOnlySinceConfirmedClear REPEAT=10
set -euo pipefail
cd -P "$(dirname "$0")/.."

sandbox() (
	. tests/e2e-env.sh || exit 1
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]] || exit 1
	export GORACE=atexit_sleep_ms=0 MOGU_STRESS=1
	"$@"
)

if [[ -n ${REPEAT:-} ]]; then
	[[ $REPEAT =~ ^[1-9][0-9]*$ ]] || { echo 'REPEAT must be a positive integer' >&2; exit 2; }
	pkg=${PKG:-./...}
	[[ $pkg != -* ]] || { echo 'PKG must be a package pattern' >&2; exit 2; }
	flags=(-race "-count=$REPEAT" -timeout=600s)
	if [[ -n ${RUN:-} ]]; then flags+=("-run=$RUN"); fi
	echo "Stress repeat ($REPEAT×): go test ${flags[*]} $pkg"
	sandbox go test "${flags[@]}" "$pkg"
	exit
fi

echo 'Stress: Go large-burst, oversized-scan, fuzz and dense-layout suites under -race (MOGU_STRESS=1)'
sandbox go test -race -count=1 -timeout=600s \
	-run '^(TestDirectLargeNativeBurstSurvivesSlowConsumer|TestDirectBackpressureDoesNotBlockClose)$' \
	./internal/daemon/backend/pi/runtime
sandbox go test -race -count=1 -timeout=600s \
	-run '^(TestScansIsolateOversizedRecordToItsFile|TestScansSkipFileWithOversizedHeader)$' \
	./internal/daemon/backend/pi/session
sandbox go test -race -count=1 -timeout=600s \
	-run '^TestDashboardLayoutNeverOverflows$' \
	./internal/tui
sandbox go test -race -count=1 -timeout=600s \
	-run '^TestLiveMarkdownSplits$' \
	./internal/tui/render
sandbox go test -race -count=1 -timeout=600s \
	-run '^(TestVerticalMoveMatchesBubblesWithoutClusters|TestVerticalMoveAlwaysLandsOnGraphemeBoundary|TestScrollGeometryMatchesTextarea)$' \
	./internal/tui/input

if [[ -d web/node_modules ]]; then
	echo 'Stress: Web transcript benchmark (MOGU_BENCH=1)'
	(cd web && MOGU_BENCH=1 npm test -- transcript-bench)
	echo 'Stress: Web E2E heavy-history and full-archive suites (MOGU_STRESS=1)'
	(cd web && MOGU_STRESS=1 MOGU_E2E_SHOTS=0 npm run e2e -- e2e/archive.spec.mjs e2e/transcript.spec.mjs)
else
	echo 'Stress: skipping Web stress suites (web/node_modules missing; run cd web && npm ci).'
fi
