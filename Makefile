.PHONY: all build dev mogud tui web test test-race test-changed test-fast verify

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

# Directly changed Go packages and Web unit tests only; see the script.
test-changed:
	@$(local_cpu) bash tests/test-changed.sh

# Opt-in: only the tests next to changed files when that is certain.
test-fast:
	@$(local_cpu) bash tests/test-changed.sh --fast
