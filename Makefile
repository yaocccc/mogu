.PHONY: all build dev mogud tui web test verify test-stress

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
test test-stress: override export RUN := $(value RUN)
test test-stress: override export PKG := $(value PKG)
test test-stress: override export JOBS := $(value JOBS)
test: override export RACE := $(value RACE)
test: override export BASE := $(value BASE)
test: override export E2E := $(value E2E)
test: override export PLAN := $(value PLAN)
test: override export NOCACHE := $(value NOCACHE)
test-stress: override export REPEAT := $(value REPEAT)

# Smart change-based verification by default (PLAN=1 to preview, BASE=main for branch diff, NOCACHE=1 to bypass pure-pkg Go cache);
# pass PKG=... or RUN=... for targeted Go tests (with optional RACE=1, JOBS=N).
test:
ifneq ($(or $(value PKG),$(value RUN)),)
	@$(local_cpu) bash tests/go-test.sh auto
else
	@$(local_cpu) bash tests/test-changed.sh
endif

# Full 3-stage verification gate (MOGU_CPU_PROFILE=verify): Stage 1 fast gates & shared builds, Stage 2 Go -race, Stage 3 browser E2E.
verify:
	@MOGU_CPU_PROFILE=verify $(local_cpu) python3 -u tests/verify.py

# On-demand stress, large-payload, and repeat (-count=REPEAT) checks.
test-stress:
	@$(local_cpu) bash tests/test-stress.sh
