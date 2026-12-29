.PHONY: all build dev mogud tui web test verify test-stress

# Share the desktop with interactive builds and tests. CI uses MOGU_CPUS=all.
cpu_runner := bash "$(CURDIR)/tests/local-cpu.sh"
local_cpu := $(cpu_runner) --balanced
LDFLAGS ?= -s -w

build: mogud tui

all: build web

dev:
	@$(local_cpu) bash tests/dev.sh

mogud: web
	$(local_cpu) go build -tags web -ldflags '$(LDFLAGS)' -o bin/ ./cmd/mogud

tui:
	$(local_cpu) go build -ldflags '$(LDFLAGS)' -o bin/ ./cmd/mogu

web: web/dist/index.html

# Include directories so removing or renaming a file also triggers a rebuild.
web/dist/index.html: web/node_modules/.package-lock.json web/index.html web/vite.config.ts web/tsconfig.json \
		$(shell find web/src web/public web/tests -print)
	cd web && exec $(local_cpu) npm run build

web/node_modules/.package-lock.json: web/package.json web/package-lock.json
	cd web && exec $(local_cpu) npm ci

# Pass filters as literal data, including regexp anchors like '$'.
test test-stress: override export RUN := $(value RUN)
test test-stress: override export PKG := $(value PKG)
test test-stress: override export JOBS := $(value JOBS)
test: override export RACE := $(value RACE)
test: override export BASE := $(value BASE)
test: override export E2E := $(value E2E)
test: override export PLAN := $(value PLAN)
test-stress: override export REPEAT := $(value REPEAT)

# Daily Git diff checks (PLAN=1 previews; BASE=main includes branch commits);
# pass PKG=... or RUN=... for targeted Go tests (with optional RACE=1).
test:
ifneq ($(or $(value PKG),$(value RUN)),)
	@$(local_cpu) bash tests/go-test.sh auto
else
	@$(local_cpu) bash tests/test-changed.sh
endif

# Full infrastructure/release gate. Share only this run's builds across checks.
verify:
	@$(cpu_runner) --verify python3 -u tests/verify.py

# Full Go and Web stress (requires Web dependencies); REPEAT runs Go only and rejects empty matches.
test-stress:
	@$(cpu_runner) bash tests/test-stress.sh
