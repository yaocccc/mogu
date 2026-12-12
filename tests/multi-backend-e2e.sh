#!/usr/bin/env bash
# From three imported CLI histories to two end-to-end 10+5+3 timelines.
# The shared PTY/Chromium harness creates and validates its own fresh HOME.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $# == 0 ]] || exit 2
exec bash tests/multi-backend/cross-client.sh --section-one
