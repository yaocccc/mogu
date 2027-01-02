.PHONY: all build dev mogud tui web release-web check-release-web build-release-web apk release test verify test-stress

local_cpu := bash tests/local-cpu.sh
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

# Refresh only the assets needed by Go installers. Never use a cached dev build.
build-release-web: web/node_modules/.package-lock.json
	cd web && MOGU_RELEASE_WEB=1 exec bash ../tests/local-cpu.sh npm run build -- --outDir .vite/release

release-web: build-release-web
	mkdir -p web/prebuilt/assets
	cp web/.vite/release/index.html web/.vite/release/web-build.json web/prebuilt/
	rm -f web/prebuilt/assets/*.gz
	cp web/.vite/release/assets/*.js.gz web/.vite/release/assets/*.css.gz web/prebuilt/assets/

# Compare the original bytes, not compressor-specific gzip streams.
check-release-web: build-release-web
	cmp web/.vite/release/index.html web/prebuilt/index.html
	cmp web/.vite/release/web-build.json web/prebuilt/web-build.json
	cp -R web/prebuilt/assets web/.vite/release/installed
	gzip -d web/.vite/release/installed/*.gz
	diff -qr -x '*.gz' web/.vite/release/assets web/.vite/release/installed

# Vite writes directly to Capacitor's Android asset root. No Cordova plugins.
apk: web/node_modules/.package-lock.json
	cd web && exec bash ../tests/local-cpu.sh npm run build -- --mode android --outDir android/app/src/main/assets/public
	cd web/android/app/src/main/assets/public && touch cordova.js cordova_plugins.js
	# Reuse the build toolchain's Apache 2.0 text for AndroidX, Cordova and ZXing.
	cat LICENSE web/node_modules/@capacitor/core/LICENSE web/node_modules/@capacitor/app/LICENSE \
		web/node_modules/tslib/LICENSE.txt web/node_modules/typescript/LICENSE.txt \
		> web/android/app/src/main/assets/public/ANDROID_LICENSES.txt
	cd web/android && exec bash ../../tests/local-cpu.sh ./gradlew :app:assembleLocal
	mkdir -p bin
	cp web/android/app/build/outputs/apk/local/app-local.apk bin/mogu-android.apk

# Upload these files individually. Other files in bin/ are not release assets.
release: build apk
	cd bin && sha256sum mogud mogu mogu-android.apk > SHA256SUMS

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
	@$(local_cpu) --verify python3 -u tests/verify.py

# Full Go and Web stress (requires Web dependencies); REPEAT runs Go only and rejects empty matches.
test-stress:
	@$(local_cpu) bash tests/test-stress.sh
