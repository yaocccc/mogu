#!/usr/bin/env bash
# Run all test-infrastructure self-tests without invoking the gates they schedule.
set -euo pipefail
cd -P "$(dirname "$0")/.."

bash tests/local-cpu.sh go build -o bin/ ./cmd/mogud
for script in tests/go-test.sh tests/local-cpu.sh tests/test-stress.sh tests/first-run.sh web/scripts/e2e.sh web/scripts/e2e-schedule.sh; do
	bash -n "$script"
done
printf 'TestAlpha\nTestBeta\nTestGamma\n' | python3 -B -I tests/test-shards.py 2 /nonexistent >/dev/null
bash tests/local-cpu.sh python3 -B -I tests/test-plan-test.py
bash tests/local-cpu.sh bash tests/test-changed-test.sh
bash tests/local-cpu.sh python3 -B -I tests/verify-test.py
bash tests/local-cpu.sh bash tests/e2e-schedule-test.sh
echo 'Sandbox self-test: the following cleanup failures and PID rejections are intentional.'
bash tests/local-cpu.sh bash tests/e2e-env-test.sh
echo 'Test infrastructure checks passed.'
