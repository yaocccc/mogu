.PHONY: all build mogud tui web test test-race

build: mogud tui

all: build web

mogud:
	go build -o bin/ ./cmd/mogud

tui:
	go build -o bin/ ./cmd/mogu

web: web/dist/index.html

# Include directories so removing or renaming a file also triggers a rebuild.
web/dist/index.html: web/node_modules/.package-lock.json web/index.html web/vite.config.ts web/tsconfig.json \
		$(shell find web/src web/public web/tests -print)
	cd web && npm run build

web/node_modules/.package-lock.json: web/package.json web/package-lock.json
	cd web && npm ci

# Pass filters as literal data, including regexp anchors like '$'.
test test-race: override export RUN := $(value RUN)
test test-race: override export PKG := $(value PKG)
test test-race: override export JOBS := $(value JOBS)
test test-race:
	@bash tests/go-test.sh $@
