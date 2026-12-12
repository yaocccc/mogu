# P7 · Final Web and cross-client checks (§7.2)

**Passed after the handoff-disclosure changes.** Tested the shared worktree based on `3c1007f6909d1282aabcb80583b850d4bcc48abf`, including untracked implementation files, not the committed tree alone. The run used a temporary source copy with no `node_modules` or `dist`. The lockfile compared byte-for-byte equal afterwards; no repair, test retry, skipped assertion or production change was needed.

| Command | Exit | Seconds | Evidence |
|---|---:|---:|---|
| `npm ci` | 0 | 1 | Installed 165 packages from a copy of the prior isolated baseline's npm content cache, in offline mode, with lifecycle scripts enabled. Node 22.19.0 / npm 10.9.3 reported engine warnings for `abbrev` and `nopt`, and deprecation warnings. No audit, download or automatic dependency upgrade. |
| `npm test` | 0 | 3 | 374 tests in 47 files passed, including disclosure and protocol contract tests. |
| `npm run typecheck` | 0 | 4 | `vue-tsc --noEmit` passed. |
| `npm run build` | 0 | 4 | Production bundle generated in the source copy's `web/dist`. |
| `npm run e2e` | 0 | 216 | Real Chromium: all 45 original top-level cases plus one nested image case passed. All four multi-backend cases passed, including omitted versus unverifiable handoff and the lost-ACK confirmation path. 50 TAP tests total, zero failures, cancellations or skips. |
| `bash tests/multi-backend-e2e.sh` | 0 | 14 | PTY TUI and Chromium on a private daemon; both 10+5+3 journeys, direct Codex draft, restart, native counters and index privacy probe passed. |

**External effects, not just rendered turns.** For the run's redacted logical ID `25ff7dadf990`, turns 1–10, 11–15, 16–18 used `pi:d9482db2d30f`, `codex:2ccdf989def9`, `pi:d9482db2d30f`. For `ccb136ae9f6a`, the corresponding targets were `codex:b5a4d8b1ea70`, `pi:eef31244eef6`, `codex:b5a4d8b1ea70`. Each journey started with one imported turn; the two journeys therefore dispatched 34 turns, plus one separate direct-Codex send. The independent counters showed 17 Pi writes/acceptances and 18 Codex writes/ACKs/native effects/matched receipts, 35 completed operations. After restart both original 18-turn histories reopened with no extra writer or send. The privacy probe checked 13 logical tables (848 cells) and one index file, separately from the native fixture stores.

## Reproduction and artifacts

Use a disposable source copy containing current tracked and untracked project files, not a copy of existing dependencies. In the shell that runs the checks:

```bash
set -euo pipefail
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.* && $CODEX_HOME == "$MOGU_E2E/"* && $PI_CODING_AGENT_DIR == "$MOGU_E2E/"* ]]
# SAFE_CACACHE is an _cacache from a trusted disposable cache for this lockfile.
mkdir -p "$HOME/.npm" "$MOGU_E2E/tmp"
cp -a "${SAFE_CACACHE:?}" "$HOME/.npm/_cacache"
export TMPDIR="$MOGU_E2E/tmp" npm_config_cache="$HOME/.npm" npm_config_offline=true
export npm_config_audit=false npm_config_fund=false PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1
export npm_config_userconfig="$MOGU_E2E/npm-user.conf" npm_config_globalconfig="$MOGU_E2E/npm-global.conf"
touch "$npm_config_userconfig" "$npm_config_globalconfig"
export MOGU_CHROMIUM=/usr/bin/google-chrome-stable GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
(cd web && npm ci && npm test && npm run typecheck && npm run build && npm run e2e)
bash tests/multi-backend-e2e.sh
```

- Commands, exact statuses and individual logs: `/tmp/mogu-e2e.4jTtZU/{results.tsv,versions,ci.log,unit.log,typecheck.log,build.log,chromium.log,journey.log}`. A preliminary shell stopped at `npm -v` **before any test** because the npm global and user settings pointed at the same empty file; the measured run used two separate empty files.
- Original browser suite screenshots: `/tmp/mogu-e2e.hxAbhA/shots/`; multi-backend screenshots: `/tmp/mogu-e2e.4dQ0Un/shots/`.
- Independent PTY/browser run: `/tmp/mogu-e2e.kNolTY/{p7-evidence.json,p7-next.pty.txt,p7-return.pty.txt,shots/}`. These paths are local temporary evidence, not distribution dependencies. The checked-in harnesses recreate them in new sandboxes.

Real clients and production adapter code were exercised against **simulated native stdio processes**, not authenticated models. No real CLI handshake was repeated here; the separate network-isolated, no-inference check and its limitations remain in [p5-integration.md](p5-integration.md). No personal daemon or native session was used.
