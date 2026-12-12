.PHONY: build test test-race

build:
	go build -o bin/ ./cmd/mogu ./cmd/mogud

# Pass filters as literal data, including regexp anchors like '$'.
test test-race: override export RUN := $(value RUN)
test test-race: override export PKG := $(value PKG)
test test-race: override export JOBS := $(value JOBS)
test test-race:
	@bash tests/go-test.sh $@
