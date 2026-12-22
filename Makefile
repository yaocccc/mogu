.PHONY: all build dev mogud tui web test test-race test-changed test-fast test-stress test-infra verify

local_cpu := bash tests/local-cpu.sh

build: mogud tui

all: build web

dev:
	@$(local_cpu) bash tests/dev.sh

mogud:
	$(local_cpu) go build -o bin/ ./cmd/mogud

tui:
	$(local_cpu) go build -o bin/ ./cmd/mogu

web: web/dist/index.html

# Include directories so removing or renaming a file also triggers a rebuild.
web/dist/index.html: web/node_modules/.package-lock.json web/index.html web/vite.config.ts web/tsconfig.json \
		$(shell find web/src web/public web/tests -print)
	cd web && exec bash ../tests/local-cpu.sh npm run build

web/node_modules/.package-lock.json: web/package.json web/package-lock.json
	cd web && exec bash ../tests/local-cpu.sh npm ci

# Pass filters as literal data, including regexp anchors like '$'.
test test-race test-changed test-fast test-stress: override export RUN := $(value RUN)
test test-race test-stress: override export PKG := $(value PKG)
test-changed test-fast: override export RACE := $(value RACE)
test-changed test-fast: override export BASE := $(value BASE)
test-changed: override export E2E := $(value E2E)
test-stress: override export REPEAT := $(value REPEAT)
test test-race test-changed test-fast test-stress: override export JOBS := $(value JOBS)
test test-race:
	@$(local_cpu) bash tests/go-test.sh $@

# Merge-candidate verification: docs, Web unit+build, Go -race, and browser E2E.
verify:
	@$(local_cpu) python3 -u tests/verify.py

# Exercise the test runners without invoking the gates they schedule.
test-infra: mogud
	@$(local_cpu) bash tests/test-changed-test.sh
	@$(local_cpu) python3 -I tests/verify-test.py
	@$(local_cpu) bash tests/e2e-schedule-test.sh
	@echo 'Sandbox self-test: the following cleanup failures and PID rejections are intentional.'
	@$(local_cpu) bash tests/e2e-env-test.sh
	@echo 'Test infrastructure checks passed.'

# Incremental regression: changed packages, reverse Go deps, docs/infra, and Web unit tests (E2E=1 to run suggested specs).
test-changed:
	@$(local_cpu) bash tests/test-changed.sh

# Fast inner loop during editing: directly changed focused Go tests and related Web unit tests.
test-fast:
	@$(local_cpu) bash tests/test-changed.sh --fast

# On-demand stress, large-payload, benchmark, and repeat (-count=REPEAT) checks.
test-stress:
	@$(local_cpu) bash tests/test-stress.sh
