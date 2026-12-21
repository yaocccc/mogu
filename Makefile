.PHONY: all build dev mogud tui web test test-race test-changed test-fast test-infra verify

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
test test-race test-changed test-fast: override export RUN := $(value RUN)
test test-race: override export PKG := $(value PKG)
test-changed test-fast: override export RACE := $(value RACE)
test test-race test-changed test-fast: override export JOBS := $(value JOBS)
test test-race:
	@$(local_cpu) bash tests/go-test.sh $@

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

# Directly changed packages and known fixture consumers; no browser tests.
test-changed:
	@$(local_cpu) bash tests/test-changed.sh

# Opt-in: narrow the incremental selection where possible.
test-fast:
	@$(local_cpu) bash tests/test-changed.sh --fast
