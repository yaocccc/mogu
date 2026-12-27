#!/usr/bin/env bash
# On-demand stress and high-frequency repeat verification:
#   make test-stress
#   make test-stress PKG=./internal/daemon RUN=TestMultiBackendDirectRoundTrip REPEAT=10
set -euo pipefail
cd -P "$(dirname "$0")/.."

sandbox() (
	. tests/e2e-env.sh || exit 1
	[[ $MOGU_E2E == /tmp/mogu-e2e.?????? && $HOME == "$MOGU_E2E/home" ]] || exit 1
	export TMPDIR="$MOGU_E2E" GORACE=atexit_sleep_ms=0 MOGU_STRESS=1
	"$@"
)

if [[ -n ${REPEAT:-} ]]; then
	[[ $REPEAT =~ ^[1-9][0-9]*$ ]] || { echo 'REPEAT must be a positive integer' >&2; exit 2; }
	pkg=${PKG:-./...}
	[[ $pkg != -* ]] || { echo 'PKG must be a package pattern' >&2; exit 2; }
	flags=(-race "-count=$REPEAT" -timeout=600s)
	if [[ -n ${RUN:-} ]]; then flags+=("-run=$RUN"); fi
	echo "Stress repeat ($REPEAT×): go test ${flags[*]} $pkg"
	output=$(sandbox go test "${flags[@]}" "$pkg") || {
		status=$?
		printf '%s\n' "$output" >&2
		exit "$status"
	}
	printf '%s\n' "$output"
	# A parent can PASS without a matching child. Go marks that package
	# [no tests to run]; require one ordinary ok summary across the pattern.
	if ! awk '$1 == "ok" && !/\[no tests to run\]/ { ran=1 } END { exit !ran }' <<<"$output"; then
		echo "No stress tests matched PKG=$pkg RUN=${RUN:-}" >&2
		exit 1
	fi
	exit 0
fi

# go test -run succeeds even when every requested test was renamed.
stress() {
	local pkg=$1 names output name
	shift
	names=$(IFS='|'; echo "$*")
	output=$(sandbox go test -race -v -count=1 -timeout=600s -run "^($names)$" "$pkg") || {
		printf '%s\n' "$output" >&2
		return 1
	}
	for name; do
		grep -E -- "^--- PASS: $name " <<<"$output" || { echo "Missing stress test: $name" >&2; return 1; }
	done
}

echo 'Stress: Go large-burst, oversized-scan, fuzz and dense-layout suites under -race (MOGU_STRESS=1)'
stress ./internal/daemon TestAgyWireDeferredHistoricalImagesNoStarvation
stress ./internal/daemon/backend/pi/runtime TestDirectLargeNativeBurstSurvivesSlowConsumer TestDirectBackpressureDoesNotBlockClose
stress ./internal/daemon/backend/pi/session TestScansIsolateOversizedRecordToItsFile TestScansSkipFileWithOversizedHeader
stress ./internal/tui TestNewSessionLayoutNeverOverflows
stress ./internal/tui/input TestVerticalMoveMatchesBubblesWithoutClusters TestVerticalMoveAlwaysLandsOnGraphemeBoundary TestScrollGeometryMatchesTextarea

if [[ ! -d web/node_modules ]]; then
	echo 'Web stress requires cd web && npm ci' >&2
	exit 1
fi
echo 'Stress: two concurrent 5 MiB images'
image_stress() {
	local name='keeps images added at the same time within the total limit'
	npm --prefix web test -- src/features/composer/tests/composer-input.test.ts \
		-t "$name" --reporter=json --outputFile="$TMPDIR/images.json"
	python3 -c '
import json, sys
with open(sys.argv[1]) as f:
    result = json.load(f)
matches = [case for suite in result["testResults"] for case in suite["assertionResults"]
           if case["title"] == sys.argv[2]]
if len(matches) != 1 or matches[0]["status"] != "passed":
    sys.exit(f"Image stress case missing, skipped or failed: {matches}")
print("PASS:", sys.argv[2])
' "$TMPDIR/images.json" "$name"
}
sandbox image_stress
echo 'Stress: Web E2E full live streams, heavy history and full archive (MOGU_STRESS=1)'
(cd web && MOGU_STRESS=1 MOGU_E2E_SHOTS=0 npm run e2e -- e2e/codex-live.spec.mjs e2e/archive.spec.mjs e2e/transcript.spec.mjs)
