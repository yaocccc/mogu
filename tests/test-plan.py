#!/usr/bin/env python3
"""Compute a minimal, conservative test plan from Git changes.

Used by both local `make test` (via tests/test-changed.sh) and CI PR jobs
(.github/workflows/ci.yml) so local and CI share one selection engine.
"""

from __future__ import annotations

import argparse
from collections import defaultdict, deque
import functools
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shlex
import subprocess
import sys
import tempfile
from typing import Any


TOOL_REPO_ROOT = Path(__file__).resolve().parents[1]
GOIMPACT_SRC_DIR = TOOL_REPO_ROOT / "tests" / "internal" / "goimpact"

# Packages where concurrency, session ownership, transport or storage races are central.
RACE_PACKAGE_PREFIXES = (
    "internal/daemon/execution",
    "internal/daemon/session",
    "internal/daemon/catalog",
    "internal/daemon/handoff",
    "internal/daemon/mcp",
    "internal/daemon/driver",
    "internal/daemon/plugin",
    "internal/daemon/quota",
    "internal/daemon/backend/pi/runtime",
    "internal/daemon/backend/codex/rpc",
    "internal/daemon/backend/stdiorpc",
    "internal/daemon/backend/agy",
    "internal/daemon/backend/agy/store",
    "internal/client",
    "internal/secure",
)

# Session-lifecycle files inside multi-concern packages.
RACE_FILE_PATTERN_STRS = (
    (
        r"^internal/daemon/(?:server|handle|binding(?:_[^/]+)?|idle|logical(?:_[^/]+)?|"
        r"route_[^/]+|native_handoff|turn_reconcile|input_queue|"
        r"interaction|projection|reload|requests)\.go$"
    ),
    r"^internal/daemon/backend/pi/(?:binding|dialog|driver|idle_proof|live_history|mcp)\.go$",
    r"^internal/daemon/backend/codex/(?:binding|compact|delete|dialogs|driver|mcp|turn_evidence)\.go$",
)
RACE_FILE_PATTERNS = tuple(re.compile(p) for p in RACE_FILE_PATTERN_STRS)

# Concurrency primitives detected in changed Go code (fallback when goimpact is skipped).
CONCURRENCY_RE = re.compile(
    r"\bsync\.(?:Mutex|RWMutex|WaitGroup|Cond|Once|Map|Pool)\b"
    r"|\bsync/atomic\b"
    r"|\batomic\.(?:Bool|Int\d*|Uint\d*|Pointer|Value|Add|Load|Store|Swap|CompareAndSwap)\w*\b"
    r"|\bgo\s+(?:func\b|[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*\s*\()"
    r"|\bmake\s*\(\s*chan\b"
    r"|\.(?:wg|ops)\.Go\("
    r"|\.(?:R?Lock|Unlock)\("
)

GO_STRIP_RE = re.compile(
    r'//[^\n]*|/\*[\s\S]*?\*/|"(?:\\.|[^"\\])*"|`[^`]*`|\'(?:\\.|[^\'\\])*\''
)

# Verified 100% pure, self-contained Go packages safe for Go's native test cache
# in non-race incremental `make test` runs (never used in -race, verify, or PKG/RUN).
PURE_CACHEABLE_GO_PKGS = frozenset({
    "./internal/tui/render",
    "./internal/tui/render/frame",
    "./internal/tui/input",
    "./internal/tui/threads",
    "./internal/filematch",
    "./internal/maputil",
    "./internal/view",
    "./internal/secure",
    "./internal/version",
    "./internal/statefile",
    "./internal/daemon/handoff",
    "./internal/daemon/execution",
    "./internal/daemon/toolview",
    "./internal/daemon/plugin/notify",
    "./internal/daemon/backend/questionnaire",
    "./internal/daemon/backend/pi/native",
    "./internal/daemon/backend/activity",
    "./internal/daemon/backend/fsutil",
    "./internal/daemon/backend/procutil",
})

# Files that verify daemon/CLI initialization and first-run boot flow.
FIRST_RUN_EXACT = {
    "tests/first-run.sh",
    "tests/fake_rpc.py",
    "tests/fake_codex_app_server.py",
    "tests/fake_agy_acp.py",
    "internal/daemon/testdata/handoff_pi.py",
    "internal/daemon/file_config.go",
    "internal/daemon/backends.go",
    "internal/daemon/backend/factory.go",
    "internal/daemon/backend/pi.go",
    "internal/daemon/backend/codex.go",
    "internal/daemon/backend/agy.go",
    "cmd/mogud/init.go",
    "cmd/mogud/doctor.go",
    "cmd/mogud/args.go",
    "cmd/mogud/main.go",
    "cmd/mogud/local.go",
    "cmd/mogu/main.go",
    "cmd/mogud/testdata/native-wire.go",
}

# Known test-infrastructure runner/self-test files (trigger test-infra.sh without forcing full Go).
INFRA_FILES = {
    "Makefile",
    "tests/go-test.sh",
    "tests/test-shards.py",
    "tests/test-plan.py",
    "tests/test-plan-test.py",
    "tests/test-changed.sh",
    "tests/test-changed-test.sh",
    "tests/test-infra.sh",
    "tests/test-stress.sh",
    "tests/verify.py",
    "tests/verify-test.py",
    "tests/local-cpu.sh",
    "tests/e2e-schedule-test.sh",
    "tests/e2e-env-test.sh",
}

STANDALONE_TEST_SCRIPTS = {
    "tests/dev.sh",
    "tests/context-preview.sh",
    "tests/multi-backend-e2e.sh",
}

NOOP_METADATA_EXACT = {
    ".gitignore",
    ".gitattributes",
    ".editorconfig",
}

WEB_ALL_E2E_EXACT = {
    "web/package.json",
    "web/package-lock.json",
    "web/vite.config.ts",
    "web/tsconfig.json",
    "web/index.html",
    "web/scripts/e2e.sh",
    "web/scripts/e2e-schedule.sh",
    "web/src/main.ts",
    "web/src/features/index.ts",
}

# Ordered mapping from Web source exact paths/prefixes to browser E2E specs.
# More specific file rules precede feature-directory fallbacks.
WEB_E2E_RULES: tuple[tuple[tuple[str, ...], tuple[str, ...]], ...] = (
    (("web/public/",), ("e2e/smoke.spec.mjs",)),
    # Sidebar sub-features
    (("web/src/features/sidebar/WorktreeCreate.vue", "web/src/features/sidebar/WorktreePicker.vue"), ("e2e/worktrees.spec.mjs",)),
    (("web/src/features/sidebar/ResumeDialog.vue",), ("e2e/sidebar.spec.mjs", "e2e/archive.spec.mjs")),
    (("web/src/features/sidebar/PluginFooter.vue", "web/src/features/sidebar/PluginPanel.vue"), ("e2e/sidebar.spec.mjs", "e2e/plugin-actions.spec.mjs")),
    (("web/src/features/sidebar/Sidebar.vue", "web/src/features/sidebar/actions.ts", "web/src/features/sidebar/list.ts", "web/src/features/sidebar/sections.ts", "web/src/features/sidebar/history.ts"), ("e2e/sidebar.spec.mjs", "e2e/archive.spec.mjs", "e2e/mobile-nav.spec.mjs")),
    (("web/src/features/sidebar/",), ("e2e/sidebar.spec.mjs", "e2e/mobile-nav.spec.mjs")),
    # Composer sub-features
    (("web/src/features/composer/ContextDialog.vue",), ("e2e/context.spec.mjs",)),
    (("web/src/features/composer/RoutePanel.vue", "web/src/features/composer/RouteStatus.vue", "web/src/features/composer/ModelControls.vue", "web/src/features/composer/ModelOptions.vue", "web/src/features/composer/models.ts"), ("e2e/composer.spec.mjs", "e2e/multi-backend.spec.mjs")),
    (("web/src/features/composer/Composer.vue", "web/src/features/composer/images.ts", "web/src/features/composer/completion.ts", "web/src/features/composer/recall.ts", "web/src/features/composer/actions.ts", "web/src/features/composer/state.ts", "web/src/features/composer/panelNav.ts"), ("e2e/composer.spec.mjs", "e2e/mobile-composer.spec.mjs")),
    (("web/src/features/composer/",), ("e2e/composer.spec.mjs",)),
    # Transcript sub-features (thoughts folded into transcript.spec.mjs; FilePreview mapped to file-preview.spec.mjs)
    (("web/src/features/transcript/FilePreview.vue", "web/src/features/transcript/filePreview.ts"), ("e2e/file-preview.spec.mjs",)),
    (("web/src/features/transcript/ToolGroup.vue", "web/src/features/transcript/ToolRow.vue"), ("e2e/transcript.spec.mjs", "e2e/tools.spec.mjs")),
    (("web/src/features/transcript/ImageStrip.vue", "web/src/features/transcript/ImageViewer.vue"), ("e2e/transcript.spec.mjs", "e2e/composer.spec.mjs")),
    (("web/src/features/transcript/",), ("e2e/transcript.spec.mjs",)),
    # Daemons
    (("web/src/features/daemons/",), ("e2e/daemons.spec.mjs",)),
    # Dashboard sub-features
    (("web/src/features/dashboard/WorktreeWidget.vue",), ("e2e/dashboard.spec.mjs", "e2e/worktrees.spec.mjs")),
    (("web/src/features/dashboard/",), ("e2e/dashboard.spec.mjs",)),
    # Dialogs & notices
    (("web/src/features/dialogs/", "web/src/features/notices/"), ("e2e/dialogs.spec.mjs",)),
    # Plugins sub-features
    (("web/src/features/plugins/SessionSummary.vue", "web/src/features/plugins/SummaryPin.vue", "web/src/features/plugins/summaryState.ts"), ("e2e/summary.spec.mjs", "e2e/plugin-actions.spec.mjs")),
    (("web/src/features/plugins/ToolViewPage.vue", "web/src/features/plugins/toolView.ts"), ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
    (("web/src/features/plugins/",), ("e2e/plugin-actions.spec.mjs", "e2e/summary.spec.mjs")),
    # Tools & inspector
    (("web/src/features/tools/",), ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
    (("web/src/features/inspector/",), ("e2e/tools.spec.mjs", "e2e/file-preview.spec.mjs", "e2e/worker.spec.mjs")),
    # Settings sub-features
    (("web/src/features/settings/AppearanceSection.vue", "web/src/features/settings/ThemePicker.vue", "web/src/features/settings/ThemeSwatch.vue"), ("e2e/themes.spec.mjs",)),
    (("web/src/features/settings/UsageSection.vue",), ("e2e/dashboard.spec.mjs", "e2e/sidebar.spec.mjs")),
    (("web/src/features/settings/PluginsSection.vue", "web/src/features/settings/plugins.ts"), ("e2e/plugin-actions.spec.mjs",)),
    (("web/src/features/settings/BackendToolsSection.vue",), ("e2e/tools.spec.mjs", "e2e/multi-backend.spec.mjs")),
    (("web/src/features/settings/ConnectionSection.vue", "web/src/features/settings/useRemoteSettings.ts"), ("e2e/daemons.spec.mjs", "e2e/shell.spec.mjs")),
    (("web/src/features/settings/SidebarSection.vue",), ("e2e/sidebar.spec.mjs", "e2e/shell.spec.mjs")),
    (("web/src/features/settings/",), ("e2e/themes.spec.mjs", "e2e/shell.spec.mjs")),
    # Fork & handoff
    (("web/src/features/fork/",), ("e2e/worker.spec.mjs", "e2e/transcript.spec.mjs", "e2e/sidebar.spec.mjs")),
    (("web/src/features/handoff/",), ("e2e/multi-backend.spec.mjs",)),
    # Styles
    (("web/src/styles/",), ("e2e/themes.spec.mjs",)),
    # Shell sub-features
    (("web/src/shell/useDrawerSwipe.ts", "web/src/shell/HeaderMenu.vue", "web/src/shell/MainHeader.vue"), ("e2e/shell.spec.mjs", "e2e/mobile-nav.spec.mjs")),
    (("web/src/shell/PaneResizer.vue", "web/src/shell/ScrollIndicators.vue"), ("e2e/shell.spec.mjs", "e2e/viewport.spec.mjs")),
    (("web/src/shell/ConnectScreen.vue",), ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
    (("web/src/shell/AppSkeleton.vue", "web/src/shell/TranscriptSkeleton.vue"), ("e2e/daemons.spec.mjs", "e2e/shell.spec.mjs")),
    (("web/src/shell/",), ("e2e/shell.spec.mjs", "e2e/viewport.spec.mjs", "e2e/mobile-nav.spec.mjs")),
    # Protocol
    (("web/src/protocol/secure.", "web/src/protocol/auth.ts"), ("e2e/secure.spec.mjs", "e2e/smoke.spec.mjs", "e2e/daemons.spec.mjs")),
    (("web/src/protocol/",), ("e2e/smoke.spec.mjs", "e2e/secure.spec.mjs", "e2e/transcript.spec.mjs", "e2e/journey.spec.mjs")),
    # Stores
    (("web/src/stores/worktrees.ts",), ("e2e/worktrees.spec.mjs",)),
    (("web/src/stores/daemon.ts", "web/src/stores/daemons.ts"), ("e2e/daemons.spec.mjs", "e2e/smoke.spec.mjs")),
    (("web/src/stores/dashboard.ts",), ("e2e/dashboard.spec.mjs",)),
    (("web/src/stores/pluginWidgets.ts",), ("e2e/plugin-actions.spec.mjs", "e2e/summary.spec.mjs")),
    (("web/src/stores/routes.ts", "web/src/stores/modelPreviews.ts"), ("e2e/multi-backend.spec.mjs", "e2e/composer.spec.mjs")),
    (("web/src/stores/prefs.ts",), ("e2e/themes.spec.mjs", "e2e/transcript.spec.mjs", "e2e/shell.spec.mjs")),
    (("web/src/stores/active.ts", "web/src/stores/activeCache.ts"), ("e2e/sidebar.spec.mjs", "e2e/daemons.spec.mjs")),
    (("web/src/stores/attachments.ts", "web/src/stores/queuedInput.ts"), ("e2e/composer.spec.mjs",)),
    (("web/src/stores/",), ("e2e/smoke.spec.mjs", "e2e/sidebar.spec.mjs", "e2e/transcript.spec.mjs", "e2e/composer.spec.mjs")),
    # Lib & UI
    (("web/src/lib/pairing.ts", "web/src/lib/daemonurl.ts"), ("e2e/secure.spec.mjs", "e2e/daemons.spec.mjs")),
    (("web/src/lib/fileLinks.ts",), ("e2e/file-preview.spec.mjs", "e2e/transcript.spec.mjs")),
    (("web/src/lib/markdown.ts", "web/src/lib/highlight.ts", "web/src/lib/codemode.ts", "web/src/ui/Markdown.vue"), ("e2e/transcript.spec.mjs", "e2e/shell.spec.mjs")),
    (("web/src/lib/viewport.ts", "web/src/lib/scroll.ts"), ("e2e/viewport.spec.mjs", "e2e/transcript.spec.mjs", "e2e/mobile-composer.spec.mjs")),
    (("web/src/lib/images.ts",), ("e2e/composer.spec.mjs", "e2e/transcript.spec.mjs")),
    (("web/src/lib/quota.ts",), ("e2e/dashboard.spec.mjs", "e2e/sidebar.spec.mjs")),
    (("web/src/lib/recent.ts", "web/src/lib/sweep.ts", "web/src/lib/working.ts"), ("e2e/sidebar.spec.mjs", "e2e/archive.spec.mjs")),
    (("web/src/lib/toolStatus.ts", "web/src/ui/ToolFrame.vue", "web/src/ui/ToolDetail"), ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
    (("web/src/",), ("e2e/smoke.spec.mjs", "e2e/journey.spec.mjs")),
)

# Ordered mapping from non-test Go/plugin paths to affected browser E2E specs.
GO_E2E_RULES: tuple[tuple[tuple[str, ...], tuple[str, ...]], ...] = (
    (("examples/plugins/context.lua",), ("e2e/context.spec.mjs",)),
    (("examples/plugins/worker.lua",), ("e2e/worker.spec.mjs", "e2e/journey.spec.mjs")),
    (("examples/plugins/updatePlan.lua",), ("e2e/tools.spec.mjs", "e2e/plugin-actions.spec.mjs")),
    (("examples/plugins/",), ("e2e/plugin-actions.spec.mjs",)),
    (("internal/daemon/worktrees.go",), ("e2e/worktrees.spec.mjs",)),
    (("internal/daemon/fs_preview",), ("e2e/file-preview.spec.mjs",)),
    (("internal/daemon/pairing", "internal/secure/", "internal/proto/pairing.go"), ("e2e/secure.spec.mjs",)),
    (("internal/daemon/context_usage.go",), ("e2e/context.spec.mjs",)),
    (("internal/daemon/dashboard",), ("e2e/dashboard.spec.mjs",)),
    (("internal/daemon/session_summary.go",), ("e2e/summary.spec.mjs",)),
    (("internal/daemon/plugin", "internal/daemon/plugins.go"), ("e2e/plugin-actions.spec.mjs", "e2e/summary.spec.mjs")),
    (("internal/daemon/toolview/", "internal/daemon/backend/tooldefs/", "internal/daemon/session_tool_view.go", "internal/daemon/tool_"), ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
    (("internal/daemon/logical_delete.go",), ("e2e/archive.spec.mjs", "e2e/sidebar.spec.mjs")),
    (("internal/daemon/backend/agy/",), ()),
    (("internal/daemon/backend/codex/",), ("e2e/codex-live.spec.mjs", "e2e/multi-backend.spec.mjs")),
    (("internal/daemon/backend/pi/",), ("e2e/smoke.spec.mjs",)),
    (("internal/daemon/handoff/", "internal/daemon/native_handoff.go", "internal/daemon/route_models.go"), ("e2e/multi-backend.spec.mjs",)),
    (("internal/daemon/route_dialog.go", "internal/daemon/interaction.go", "internal/daemon/directory_trust.go", "internal/daemon/notification.go"), ("e2e/dialogs.spec.mjs",)),
    (("internal/daemon/route_fork.go",), ("e2e/worker.spec.mjs", "e2e/transcript.spec.mjs")),
    (("internal/daemon/route_history.go", "internal/daemon/history.go", "internal/daemon/projection.go", "internal/daemon/stream_display.go"), ("e2e/transcript.spec.mjs",)),
    (("internal/daemon/route_send.go", "internal/daemon/input_queue.go", "internal/daemon/route_state.go", "internal/daemon/route_commands.go", "internal/daemon/route_compact.go", "internal/daemon/files.go"), ("e2e/composer.spec.mjs",)),
    (("internal/daemon/projects.go", "internal/daemon/indexed_titles.go", "internal/daemon/route_catalog.go", "internal/daemon/route_rename.go"), ("e2e/sidebar.spec.mjs",)),
    (("internal/daemon/usage", "internal/daemon/quota/"), ("e2e/dashboard.spec.mjs", "e2e/sidebar.spec.mjs")),
    (("internal/proto/", "internal/view/", "cmd/mogud/", "internal/daemon/server.go", "internal/daemon/handle.go"), ("e2e/smoke.spec.mjs", "e2e/journey.spec.mjs")),
    (("internal/daemon/",), ("e2e/smoke.spec.mjs",)),
)


def add_reason(target: list[str], reason: str) -> None:
    if reason and reason not in target:
        target.append(reason)


def is_buildable_go_dir(root: Path, rel_dir: str) -> bool:
    if not rel_dir:
        return any(root.glob("*.go"))
    for part in rel_dir.split("/"):
        if part in ("testdata", "vendor") or part.startswith((".", "_")):
            return False
    d = root / rel_dir
    return d.is_dir() and any(d.glob("*.go"))


def is_go_test_file(path: str) -> bool:
    return path.endswith("_test.go")


def is_web_test_file(path: str) -> bool:
    return bool(re.search(r"\.(?:test|spec)\.[cm]?[jt]sx?$", path))


def is_web_ts_or_vue(path: str) -> bool:
    return bool(re.search(r"\.(?:vue|[cm]?tsx?)$", path))


def is_web_source_code(path: str) -> bool:
    return bool(re.search(r"\.(?:vue|[cm]?[jt]sx?)$", path)) and not is_web_test_file(path)


def web_file_uses_theme_vars(root: Path, path: str, exists: bool) -> bool:
    if path.startswith("web/src/styles/"):
        return True
    if not exists:
        return False
    try:
        return "var(--mg-" in (root / path).read_text(encoding="utf-8", errors="ignore")
    except OSError:
        return True


def package_matches_race_prefix(pkg_dir: str) -> bool:
    return any(pkg_dir == p or pkg_dir.startswith(p + "/") for p in RACE_PACKAGE_PREFIXES)


def file_triggers_race(root: Path, path: str, exists: bool) -> str | None:
    if not path.endswith(".go"):
        return None
    pkg_dir = os.path.dirname(path)
    if package_matches_race_prefix(pkg_dir):
        return f"concurrency/lifecycle package {pkg_dir} ({path})"
    for pat in RACE_FILE_PATTERNS:
        if pat.match(path):
            return f"session-lifecycle file {path}"
    if exists:
        p = root / path
        if p.is_file():
            try:
                clean = GO_STRIP_RE.sub(" ", p.read_text(encoding="utf-8", errors="ignore"))
            except OSError:
                return f"unreadable Go file {path}"
            if CONCURRENCY_RE.search(clean):
                return f"concurrency primitives in {path}"
    return None


def map_web_e2e(path: str) -> tuple[bool, list[str]]:
    """Return (all_e2e, specs) for a Web file path."""
    if path in WEB_ALL_E2E_EXACT or path.startswith("web/src/ext/"):
        return True, []
    if path.startswith("web/e2e/"):
        if path.endswith(".spec.mjs"):
            return False, [path.removeprefix("web/")]
        return path.endswith(".mjs"), []
    if is_web_test_file(path) or path.startswith("web/tests/"):
        return False, []
    for prefixes, specs in WEB_E2E_RULES:
        if any(path == p or path.startswith(p) for p in prefixes):
            return False, list(specs)
    return False, []


def map_go_e2e(path: str) -> list[str]:
    """Return affected browser E2E specs for non-test Go / backend / plugin paths."""
    if is_go_test_file(path):
        return []
    if path.startswith("examples/plugins/") and not path.endswith(".lua"):
        return []
    for prefixes, specs in GO_E2E_RULES:
        if any(path == p or path.startswith(p) for p in prefixes):
            return list(specs)
    return []


def collect_git_changes(
    root: Path, base: str | None, git_range: str | None
) -> tuple[str, list[dict[str, str]], bool]:
    """Return (base_label, changes, missing_head)."""
    if git_range:
        proc = subprocess.run(
            ["git", "diff", "--name-status", "-M", "-z", git_range, "--"],
            cwd=root,
            capture_output=True,
        )
        if proc.returncode != 0:
            raise RuntimeError(f"cannot resolve git range {git_range}: {proc.stderr.decode(errors='replace').strip()}")
        return git_range, parse_name_status_z(proc.stdout), False

    if base:
        mb = subprocess.run(
            ["git", "merge-base", base, "HEAD"],
            cwd=root,
            capture_output=True,
            text=True,
        )
        if mb.returncode != 0:
            raise RuntimeError(f"cannot resolve BASE={base}: {mb.stderr.strip()}")
        diff_base = mb.stdout.strip()
        label = f"{base} ({diff_base[:7]})"
    else:
        head = subprocess.run(
            ["git", "rev-parse", "--verify", "-q", "HEAD"],
            cwd=root,
            capture_output=True,
            text=True,
        )
        if head.returncode != 0:
            return "working tree", [], True
        diff_base = "HEAD"
        label = "HEAD"

    tracked = subprocess.check_output(
        ["git", "diff", "--name-status", "-M", "-z", diff_base, "--"],
        cwd=root,
    )
    untracked = subprocess.check_output(
        ["git", "ls-files", "-z", "--others", "--exclude-standard"],
        cwd=root,
    )
    changes = parse_name_status_z(tracked)
    seen = {(c["status"], c["path"], c.get("old_path", "")) for c in changes}
    for raw in untracked.split(b"\0"):
        if not raw:
            continue
        p = os.fsdecode(raw)
        key = ("A", p, "")
        if key not in seen:
            seen.add(key)
            changes.append({"status": "A", "path": p})
    return label, changes, False


def resolve_diff_base(root: Path, base: str | None, git_range: str | None) -> str:
    if git_range:
        return ""
    if base:
        mb = subprocess.run(
            ["git", "merge-base", base, "HEAD"],
            cwd=root,
            capture_output=True,
            text=True,
        )
        if mb.returncode == 0 and mb.stdout.strip():
            return mb.stdout.strip()
    return "HEAD"


def parse_name_status_z(data: bytes) -> list[dict[str, str]]:
    tokens = [os.fsdecode(t) for t in data.split(b"\0")]
    out: list[dict[str, str]] = []
    i = 0
    while i < len(tokens):
        code = tokens[i]
        i += 1
        if not code:
            continue
        kind = code[0]
        if kind in ("R", "C"):
            if i + 1 >= len(tokens):
                break
            old_path, new_path = tokens[i], tokens[i + 1]
            i += 2
            out.append({"status": kind, "old_path": old_path, "path": new_path})
        else:
            if i >= len(tokens):
                break
            path = tokens[i]
            i += 1
            out.append({"status": kind, "path": path})
    return out


@functools.lru_cache(maxsize=1)
def ensure_goimpact_bin() -> Path | None:
    """Return cached goimpact binary in GOCACHE/mogu-tools, building atomically on miss."""
    if not (GOIMPACT_SRC_DIR / "main.go").is_file():
        return None
    try:
        env_out = subprocess.check_output(
            ["go", "env", "GOCACHE", "GOVERSION", "GOOS", "GOARCH"],
            cwd=TOOL_REPO_ROOT,
            stderr=subprocess.DEVNULL,
            text=True,
        ).splitlines()
    except (OSError, subprocess.CalledProcessError):
        return None
    if len(env_out) < 4 or not env_out[0]:
        return None
    gocache, goversion, goos, goarch = env_out[0], env_out[1], env_out[2], env_out[3]

    h = hashlib.sha256()
    h.update(f"{goversion}|{goos}|{goarch}\n".encode())
    for src in sorted(GOIMPACT_SRC_DIR.glob("*.go")):
        if src.name.endswith("_test.go"):
            continue
        h.update(src.name.encode())
        h.update(b"\0")
        h.update(src.read_bytes())
        h.update(b"\0")
    tools_dir = Path(gocache) / "mogu-tools"
    target = tools_dir / f"goimpact-{h.hexdigest()[:16]}"
    if target.is_file() and not target.is_symlink() and os.access(target, os.X_OK):
        return target

    try:
        if tools_dir.is_symlink():
            return None
        tools_dir.mkdir(parents=True, mode=0o700, exist_ok=True)
        fd, tmp_name = tempfile.mkstemp(prefix=".goimpact.", dir=tools_dir)
        os.close(fd)
        tmp_path = Path(tmp_name)
        try:
            proc = subprocess.run(
                ["go", "build", "-o", str(tmp_path), "./tests/internal/goimpact"],
                cwd=TOOL_REPO_ROOT,
                capture_output=True,
                text=True,
            )
            if proc.returncode != 0:
                tmp_path.unlink(missing_ok=True)
                return None
            os.chmod(tmp_path, 0o700)
            os.replace(tmp_path, target)
            return target
        except OSError:
            tmp_path.unlink(missing_ok=True)
            return None
    except OSError:
        return None


def run_goimpact(
    root: Path,
    changes: list[dict[str, str]],
    *,
    diff_base: str = "",
    git_range: str = "",
    extra_pkgs: list[str] | None = None,
    extra_reasons: dict[str, list[str]] | None = None,
) -> dict[str, Any] | None:
    if not (root / "go.mod").is_file():
        return None
    binary = ensure_goimpact_bin()
    if binary is None:
        return None
    goos = sys.platform
    if goos.startswith("linux"):
        goos = "linux"
    elif goos == "darwin":
        goos = "darwin"
    mach = platform.machine().lower()
    goarch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(mach, "")
    payload = {
        "changes": changes,
        "diff_base": diff_base,
        "git_range": git_range,
        "extra_pkgs": sorted(extra_pkgs or []),
        "extra_reasons": extra_reasons or {},
        "race_package_prefixes": list(RACE_PACKAGE_PREFIXES),
        "race_file_patterns": list(RACE_FILE_PATTERN_STRS),
        "goos": goos,
        "goarch": goarch,
    }
    try:
        proc = subprocess.run(
            [str(binary), "--root", str(root)],
            input=json.dumps(payload),
            capture_output=True,
            text=True,
            timeout=30,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0:
        print(f"test-plan: goimpact failed ({proc.stderr.strip()}); falling back to conservative package plan", file=sys.stderr)
        return None
    try:
        return json.loads(proc.stdout)
    except json.JSONDecodeError:
        return None


def expand_go_revdeps(root: Path, seed_pkgs: list[str]) -> tuple[dict[str, list[str]], bool]:
    """Conservative fallback revdep expander: transitive .Imports + 1-hop test imports."""
    gomod = root / "go.mod"
    if not seed_pkgs or not gomod.is_file():
        return {}, False
    module = ""
    for line in gomod.read_text(encoding="utf-8", errors="ignore").splitlines():
        parts = line.split()
        if len(parts) >= 2 and parts[0] == "module":
            module = parts[1]
            break
    if not module:
        return {}, False

    proc = subprocess.run(
        [
            "go",
            "list",
            "-f",
            '{{.ImportPath}}\t{{len .TestGoFiles}} {{len .XTestGoFiles}}\t{{join .Imports " "}}\t{{join .TestImports " "}} {{join .XTestImports " "}}',
            "./...",
        ],
        cwd=root,
        capture_output=True,
        text=True,
    )
    if proc.returncode != 0:
        return {}, True

    prod_rdeps: dict[str, set[str]] = defaultdict(set)
    test_rdeps: dict[str, set[str]] = defaultdict(set)
    has_tests: dict[str, bool] = {}
    for line in proc.stdout.splitlines():
        parts = line.split("\t")
        if len(parts) < 4:
            continue
        pkg, counts, prod_deps, test_deps = parts[0], parts[1].split(), parts[2].split(), parts[3].split()
        has_tests[pkg] = any(int(c) > 0 for c in counts)
        for dep in prod_deps:
            if dep == module or dep.startswith(module + "/"):
                prod_rdeps[dep].add(pkg)
        for dep in test_deps:
            if dep == module or dep.startswith(module + "/"):
                test_rdeps[dep].add(pkg)

    seed_set = {f"{module}/{p.removeprefix('./')}" for p in seed_pkgs}
    reasons: dict[str, list[str]] = defaultdict(list)
    for seed in sorted(seed_pkgs):
        seed_imp = f"{module}/{seed.removeprefix('./')}"
        prod_closure = {seed_imp}
        q = deque([seed_imp])
        while q:
            cur = q.popleft()
            for nxt in sorted(prod_rdeps.get(cur, ())):
                if nxt in prod_closure:
                    continue
                prod_closure.add(nxt)
                q.append(nxt)
                if nxt not in seed_set and has_tests.get(nxt) and nxt.startswith(module + "/"):
                    rel = "./" + nxt[len(module) + 1 :]
                    add_reason(reasons[rel], f"reverse dependency of {seed}")
        # Strictly 1-hop test dependents of prod_closure (never traverse prod_rdeps out of test-only deps).
        for p in sorted(prod_closure):
            for nxt in sorted(test_rdeps.get(p, ())):
                if nxt not in seed_set and nxt not in prod_closure and has_tests.get(nxt) and nxt.startswith(module + "/"):
                    rel = "./" + nxt[len(module) + 1 :]
                    add_reason(reasons[rel], f"test reverse dependency of {seed}")
    return dict(reasons), False


def build_plan(
    root: Path,
    changes: list[dict[str, str]],
    base_label: str,
    *,
    missing_head: bool = False,
    race_opt: str = "auto",
    e2e_opt: str = "auto",
    skip_go_list: bool = False,
    diff_base: str = "",
    git_range: str = "",
) -> dict[str, Any]:
    docs_reasons: list[str] = []
    infra_reasons: list[str] = []
    first_run_reasons: list[str] = []
    full_go_reasons: list[str] = []
    race_reasons: list[str] = []
    full_repo = False

    pkg_reasons: dict[str, list[str]] = defaultdict(list)
    extra_go_pkg_reasons: dict[str, list[str]] = defaultdict(list)
    prod_changed_pkgs: set[str] = set()
    go_touched = False
    gofmt_files: set[str] = set()

    web_all_reasons: list[str] = []
    web_related_files: set[str] = set()
    web_test_files: set[str] = set()
    web_boundary_files: set[str] = set()
    web_boundary_full = False
    web_reasons: list[str] = []
    web_typecheck = False
    web_build = False

    e2e_all_reasons: list[str] = []
    e2e_spec_reasons: dict[str, list[str]] = defaultdict(list)
    e2e_deleted_specs: set[str] = set()

    def add_pkg(pkg_dir: str, reason: str, *, prod: bool = True, extra: bool = False) -> None:
        add_reason(pkg_reasons[pkg_dir], reason)
        if prod:
            prod_changed_pkgs.add(pkg_dir)
        if extra:
            add_reason(extra_go_pkg_reasons[f"./{pkg_dir}"], reason)

    def add_e2e_spec(spec: str, reason: str) -> None:
        add_reason(e2e_spec_reasons[spec], reason)

    def mark_full_go(reason: str) -> None:
        add_reason(full_go_reasons, reason)
        add_reason(race_reasons, reason)

    def classify_path(path: str, *, deleted: bool) -> None:
        nonlocal full_repo, go_touched, web_typecheck, web_build, web_boundary_full
        exists = not deleted and (root / path).exists()

        if path == ".github/workflows/ci.yml":
            full_repo = True
            web_boundary_full = True
            for bucket in (docs_reasons, infra_reasons, first_run_reasons, web_all_reasons, web_reasons, e2e_all_reasons):
                add_reason(bucket, f"changed {path}")
            mark_full_go(f"changed {path}")
            web_typecheck = True
            web_build = True
            return

        if path in NOOP_METADATA_EXACT or path.startswith(".github/ISSUE_TEMPLATE/") or path == ".github/pull_request_template.md" or "/__pycache__/" in f"/{path}":
            return

        if path.endswith(".md") or path.startswith("docs/") or os.path.basename(path).startswith("LICENSE") or path == "tests/check-docs.py":
            add_reason(docs_reasons, f"changed {path}")
            return

        if path in INFRA_FILES:
            add_reason(infra_reasons, f"changed {path}")
            return

        if path.startswith("tests/internal/goimpact/"):
            add_reason(infra_reasons, f"changed {path}")
            if path.endswith(".go") and is_buildable_go_dir(root, "tests/internal/goimpact"):
                go_touched = True
                if exists:
                    gofmt_files.add(path)
                add_pkg("tests/internal/goimpact", f"changed {path}", prod=not is_go_test_file(path))
            return

        if path in ("tests/e2e-env.sh", "tests/e2e-stop.py"):
            add_reason(infra_reasons, f"core sandbox {path}")
            add_reason(first_run_reasons, f"core sandbox {path}")
            mark_full_go(f"core sandbox {path}")
            add_reason(e2e_all_reasons, f"core sandbox {path}")
            return

        if path == "tests/first-run.sh":
            add_reason(first_run_reasons, f"changed {path}")
            return

        if path in STANDALONE_TEST_SCRIPTS or path.startswith("examples/systemd/"):
            return

        if path in ("tests/fake_rpc.py", "tests/fake_daemon_blank.py"):
            go_touched = True
            for d in ("internal/daemon", "internal/daemon/backend/pi", "internal/daemon/backend/pi/runtime", "cmd/mogud"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, f"fake Pi fixture {path}", prod=False, extra=True)
            if path == "tests/fake_rpc.py":
                add_reason(first_run_reasons, f"changed {path}")
                add_e2e_spec("e2e/smoke.spec.mjs", f"changed {path}")
            return

        if path == "tests/fake_codex_app_server.py":
            go_touched = True
            for d in ("internal/daemon", "internal/daemon/backend/codex", "internal/daemon/backend/codex/rpc", "cmd/mogud"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, f"fake Codex fixture {path}", prod=False, extra=True)
            add_reason(first_run_reasons, f"changed {path}")
            add_e2e_spec("e2e/codex-live.spec.mjs", f"changed {path}")
            return

        if path == "tests/fake_agy_acp.py":
            go_touched = True
            for d in ("internal/daemon", "internal/daemon/backend/agy", "internal/daemon/backend/agy/store", "cmd/mogud"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, f"fake AGY fixture {path}", prod=False, extra=True)
            add_reason(first_run_reasons, f"changed {path}")
            return

        if path == "internal/daemon/testdata/handoff_pi.py":
            go_touched = True
            for d in ("internal/daemon", "internal/daemon/backend/pi"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, f"handoff Pi fixture {path}", prod=False, extra=True)
            add_reason(first_run_reasons, f"changed {path}")
            add_e2e_spec("e2e/codex-live.spec.mjs", f"changed {path}")
            add_e2e_spec("e2e/multi-backend.spec.mjs", f"changed {path}")
            return

        if path == "tests/fixtures/transcript.json":
            go_touched = True
            if is_buildable_go_dir(root, "internal/tui"):
                add_pkg("internal/tui", f"transcript fixture {path}", prod=False, extra=True)
            web_test_files.add("tests/transcript-contract.test.ts")
            add_reason(web_reasons, f"changed {path}")
            add_e2e_spec("e2e/transcript.spec.mjs", f"changed {path}")
            return

        if path == "tests/multi-backend/trace/mixed.json":
            go_touched = True
            for d in ("internal/daemon", "internal/tui"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, f"trace fixture {path}", prod=False, extra=True)
            web_test_files.add("tests/client-trace.test.ts")
            add_reason(web_reasons, f"changed {path}")
            return

        if path.startswith("examples/plugins/") and path.endswith(".lua"):
            add_reason(docs_reasons, f"changed example plugin {path}")
            go_touched = True
            for d in ("internal/daemon/plugin", "internal/daemon"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, f"example plugin {path}", prod=False, extra=True)
            for spec in map_go_e2e(path):
                add_e2e_spec(spec, f"changed {path}")
            return

        if path in ("go.mod", "go.sum"):
            go_touched = True
            add_reason(first_run_reasons, f"changed {path}")
            mark_full_go(f"dependency manifest {path}")
            return

        if path.startswith("web/"):
            if path == "web/src/protocol/types.generated.ts" and is_buildable_go_dir(root, "internal/proto"):
                go_touched = True
                add_pkg("internal/proto", f"generated protocol types {path}", prod=False, extra=True)
            classify_web_path(path, deleted=deleted, exists=exists)
            return

        if path.startswith("tests/"):
            rel_dir = os.path.dirname(path)
            if path.endswith(".go") and is_buildable_go_dir(root, rel_dir):
                go_touched = True
                if exists:
                    gofmt_files.add(path)
                add_pkg(rel_dir, f"changed {path}", prod=not is_go_test_file(path))
                return
            if path.startswith(("tests/multi-backend/", "tests/ptyshot/")):
                return
            go_touched = True
            mark_full_go(f"unclassified test harness file {path}")
            return

        # Cross-module hooks for specific Go paths.
        if path in ("internal/proto/proto.go", "internal/proto/routes.go"):
            add_reason(docs_reasons, f"protocol definition {path}")
            web_test_files.add("tests/contract.test.ts")
            add_reason(web_reasons, f"protocol definition {path}")
        elif path == "internal/proto/pairing.go":
            add_reason(docs_reasons, f"protocol definition {path}")
            web_test_files.update(("tests/contract.test.ts", "tests/pairing.test.ts", "tests/secure.test.ts"))
            add_reason(web_reasons, f"pairing protocol {path}")
        elif path == "internal/proto/apply.go":
            web_test_files.add("tests/apply.test.ts")
            add_reason(web_reasons, f"snapshot apply {path}")
        elif path.startswith("internal/view/") and path.endswith(".go") and not is_go_test_file(path):
            web_test_files.add("tests/contract.test.ts")
            add_reason(web_reasons, f"view DTO {path}")
        elif path.startswith("internal/daemon/backend/") and os.path.dirname(path) == "internal/daemon/backend" and path.endswith(".go") and not is_go_test_file(path):
            web_test_files.add("tests/backend-boundary.test.ts")
            web_boundary_full = True
            add_reason(web_reasons, f"backend factory {path}")

        if path in FIRST_RUN_EXACT or (path.startswith("internal/daemon/backend/agy/") and not is_go_test_file(path)):
            add_reason(first_run_reasons, f"changed {path}")

        for spec in map_go_e2e(path):
            add_e2e_spec(spec, f"changed {path}")

        race_why = file_triggers_race(root, path, exists)
        if race_why:
            add_reason(race_reasons, race_why)

        if path.endswith(".go"):
            go_touched = True
            if exists:
                gofmt_files.add(path)

        cur = path
        while "/" in cur:
            cur = cur.rsplit("/", 1)[0]
            if is_buildable_go_dir(root, cur):
                go_touched = True
                is_prod = not is_go_test_file(path) and "/testdata/" not in path and not path.endswith("/testdata")
                add_pkg(cur, f"changed {path}", prod=is_prod)
                return
            if path.endswith(".go") and deleted:
                break

        if path.endswith(".go"):
            go_touched = True
            mark_full_go(f"removed or root-level Go package ({path})")

    def classify_web_path(path: str, *, deleted: bool, exists: bool) -> None:
        nonlocal web_typecheck, web_build, web_boundary_full
        rel = path.removeprefix("web/")

        if path == "web/scripts/e2e-schedule.sh":
            add_reason(infra_reasons, f"changed {path}")
        if path == "web/scripts/vitest-changed.mjs":
            add_reason(infra_reasons, f"changed {path}")
            add_reason(web_all_reasons, f"Web runner {path}")
            add_reason(web_reasons, f"Web runner {path}")
            return

        if path.startswith("web/e2e/") or path.startswith("web/scripts/e2e"):
            if path.endswith(".spec.mjs") and deleted:
                e2e_deleted_specs.add(rel)
                return
            all_e2e, specs = map_web_e2e(path)
            if all_e2e:
                add_reason(e2e_all_reasons, f"changed {path}")
            else:
                for s in specs:
                    add_e2e_spec(s, f"changed {path}")
            return

        all_e2e, specs = map_web_e2e(path)
        if all_e2e:
            add_reason(e2e_all_reasons, f"changed {path}")
        else:
            for s in specs:
                add_e2e_spec(s, f"changed {path}")

        if path in ("web/package.json", "web/package-lock.json", "web/tsconfig.json", "web/vite.config.ts", "web/index.html"):
            web_typecheck = True
            web_build = True
            web_boundary_full = True
            add_reason(web_all_reasons, f"Web config {path}")
            add_reason(web_reasons, f"Web config {path}")
            return

        if is_web_ts_or_vue(path):
            web_typecheck = True
            if not is_web_test_file(path):
                web_build = True
        elif path.startswith("web/src/styles/") or path.startswith("web/public/"):
            web_build = True

        if path.startswith("web/src/styles/") and path.endswith(".css"):
            web_test_files.update(("tests/themes.test.ts", "tests/backend-boundary.test.ts"))
            if exists:
                web_boundary_files.add(rel)
            else:
                web_boundary_full = True
            add_reason(web_reasons, f"Web style {path}")
            return
        if path.startswith("web/public/"):
            web_test_files.add("tests/backend-boundary.test.ts")
            if exists:
                web_boundary_files.add(rel)
            else:
                web_boundary_full = True
            add_reason(web_reasons, f"Web asset {path}")
            return

        if deleted or not exists:
            web_boundary_full = True
            add_reason(web_all_reasons, f"deleted Web file {path}")
            add_reason(web_reasons, f"deleted Web file {path}")
            return

        if is_web_test_file(path):
            web_test_files.add(rel)
            if path == "web/tests/backend-boundary.test.ts":
                web_boundary_full = True
            add_reason(web_reasons, f"Web test {path}")
            return

        if path.startswith("web/tests/"):
            web_related_files.add(rel)
            add_reason(web_reasons, f"Web test helper {path}")
            return

        if is_web_source_code(path):
            web_related_files.add(rel)
            web_test_files.update(("tests/security.test.ts", "tests/backend-boundary.test.ts"))
            web_boundary_files.add(rel)
            if web_file_uses_theme_vars(root, path, exists):
                web_test_files.add("tests/themes.test.ts")
            add_reason(web_reasons, f"Web source {path}")
            return

        web_boundary_full = True
        add_reason(web_all_reasons, f"unclassified Web file {path}")
        add_reason(web_reasons, f"unclassified Web file {path}")

    if missing_head:
        go_touched = True
        mark_full_go("no HEAD commit")
    else:
        for ch in changes:
            st = ch["status"]
            if st == "R":
                classify_path(ch["old_path"], deleted=True)
                classify_path(ch["path"], deleted=False)
            elif st == "D":
                classify_path(ch["path"], deleted=True)
            else:
                classify_path(ch["path"], deleted=False)

    if e2e_deleted_specs and not e2e_all_reasons and not e2e_spec_reasons:
        add_e2e_spec("e2e/smoke.spec.mjs", f"deleted E2E spec(s) {', '.join(sorted(e2e_deleted_specs))}")

    for spec in list(e2e_spec_reasons.keys()):
        if not (root / "web" / spec).is_file():
            del e2e_spec_reasons[spec]

    go_full = bool(full_go_reasons)
    go_pkg_plans: list[dict[str, Any]] = []
    goimpact_used = False

    if not go_full and (go_touched or extra_go_pkg_reasons) and not skip_go_list:
        impact = run_goimpact(
            root,
            changes,
            diff_base=diff_base,
            git_range=git_range,
            extra_pkgs=list(extra_go_pkg_reasons.keys()),
            extra_reasons=dict(extra_go_pkg_reasons),
        )
        if impact is not None:
            goimpact_used = True
            if impact.get("full"):
                go_full = True
                for r in impact.get("full_reasons") or []:
                    mark_full_go(r)
            else:
                for p in impact.get("packages") or []:
                    pkg = p["pkg"]
                    is_race = bool(p.get("race"))
                    rreasons = list(p.get("race_reasons") or [])
                    if race_opt == "1":
                        is_race = True
                        rreasons = ["forced by RACE=1"]
                    elif race_opt == "0":
                        is_race = False
                        rreasons = []
                    go_pkg_plans.append({
                        "pkg": pkg,
                        "mode": p.get("mode") or "package",
                        "run_pattern": p.get("run_pattern") or "",
                        "test_count": int(p.get("test_count") or 0),
                        "total_tests": int(p.get("total_tests") or 0),
                        "race": is_race,
                        "race_reasons": rreasons,
                        "cacheable": (not is_race) and (pkg in PURE_CACHEABLE_GO_PKGS),
                        "reasons": list(p.get("reasons") or []),
                    })
                arch = impact.get("archtest") or {}
                if arch.get("needed") and is_buildable_go_dir(root, "internal/archtest"):
                    arch_race = race_opt == "1"
                    arch_pat = arch.get("run_pattern") or ""
                    go_pkg_plans.append({
                        "pkg": "./internal/archtest",
                        "mode": "focused" if arch_pat else "package",
                        "run_pattern": arch_pat,
                        "test_count": arch_pat.count("|") + 1 if arch_pat else 0,
                        "total_tests": 5,
                        "race": arch_race,
                        "race_reasons": ["forced by RACE=1"] if arch_race else [],
                        "cacheable": False,
                        "reasons": list(arch.get("reasons") or ["architecture & backend-boundary guard"]),
                    })
                go_pkg_plans.sort(key=lambda item: item["pkg"])

    if not go_full and not goimpact_used:
        # Conservative fallback (used with --no-go-list or when Go toolchain is unavailable).
        go_packages: dict[str, list[str]] = defaultdict(list)
        if pkg_reasons:
            for pkg_dir in sorted(pkg_reasons.keys()):
                for r in pkg_reasons[pkg_dir]:
                    add_reason(go_packages[f"./{pkg_dir}"], r)
            if not skip_go_list and prod_changed_pkgs:
                seed_list = sorted(f"./{d}" for d in prod_changed_pkgs)
                rev_reasons, rev_failed = expand_go_revdeps(root, seed_list)
                if rev_failed:
                    mark_full_go("go list failed while expanding reverse dependencies")
                    go_full = True
                else:
                    for rpkg, rlist in sorted(rev_reasons.items()):
                        for r in rlist:
                            add_reason(go_packages[rpkg], r)

        if go_touched and not go_full and is_buildable_go_dir(root, "internal/archtest"):
            add_reason(go_packages["./internal/archtest"], "architecture & backend-boundary guard")

        if not go_full:
            fallback_race = (race_opt == "1") or (race_opt == "auto" and bool(race_reasons))
            for pkg in sorted(go_packages.keys()):
                pkg_is_race = fallback_race
                if race_opt == "auto" and pkg == "./internal/archtest":
                    pkg_is_race = False
                elif race_opt == "auto" and fallback_race and pkg in PURE_CACHEABLE_GO_PKGS and not package_matches_race_prefix(pkg.removeprefix("./")):
                    pkg_is_race = False
                go_pkg_plans.append({
                    "pkg": pkg,
                    "mode": "package",
                    "run_pattern": "",
                    "test_count": 0,
                    "total_tests": 0,
                    "race": pkg_is_race,
                    "race_reasons": ["forced by RACE=1"] if race_opt == "1" else (list(race_reasons) if pkg_is_race else []),
                    "cacheable": (not pkg_is_race) and (pkg in PURE_CACHEABLE_GO_PKGS),
                    "reasons": go_packages[pkg],
                })

    if go_full:
        go_pkg_plans = []

    go_run = go_full or bool(go_pkg_plans) or bool(gofmt_files)

    all_pkg_race_reasons: list[str] = []
    for p in go_pkg_plans:
        for r in p["race_reasons"]:
            add_reason(all_pkg_race_reasons, r)

    if race_opt == "1":
        go_mode = "test-race"
        race_reasons_out = ["forced by RACE=1"]
    elif race_opt == "0":
        go_mode = "test"
        race_reasons_out = ["disabled by RACE=0"]
    elif go_full and race_reasons:
        go_mode = "test-race"
        race_reasons_out = list(race_reasons)
    elif any(p["race"] for p in go_pkg_plans):
        go_mode = "test-race"
        race_reasons_out = all_pkg_race_reasons or list(race_reasons)
    else:
        go_mode = "test"
        race_reasons_out = []

    vet_pkgs = ["./..."] if go_full else sorted({p["pkg"] for p in go_pkg_plans})

    if web_all_reasons:
        web_mode, web_run, web_related_out, web_test_out = "all", True, [], []
        web_boundary_out: list[str] = []
    elif web_related_files:
        web_mode, web_run, web_related_out, web_test_out = "related", True, sorted(web_related_files), sorted(web_test_files)
        web_boundary_out = [] if web_boundary_full else sorted(web_boundary_files)
    elif web_test_files:
        web_mode, web_run, web_related_out, web_test_out = "files", True, [], sorted(web_test_files)
        web_boundary_out = [] if web_boundary_full else sorted(web_boundary_files)
    else:
        web_mode, web_run, web_related_out, web_test_out = "none", web_typecheck or web_build, [], []
        web_boundary_out = []

    e2e_all = bool(e2e_all_reasons)
    e2e_specs = [] if e2e_all else sorted(e2e_spec_reasons.keys())
    e2e_affected = e2e_all or bool(e2e_specs)
    e2e_skipped = e2e_affected and e2e_opt == "0"
    e2e_run = e2e_affected and not e2e_skipped

    empty = not (docs_reasons or infra_reasons or first_run_reasons or go_run or web_run or e2e_affected)

    return {
        "base_label": base_label,
        "changes": changes,
        "empty": empty,
        "full_repo": full_repo,
        "docs": {"run": bool(docs_reasons), "reasons": docs_reasons},
        "infra": {"run": bool(infra_reasons), "reasons": infra_reasons},
        "first_run": {"run": bool(first_run_reasons), "reasons": first_run_reasons},
        "go": {
            "run": go_run,
            "full": go_full,
            "full_reasons": full_go_reasons,
            "mode": go_mode,
            "race_reasons": race_reasons_out,
            "packages": go_pkg_plans,
            "gofmt_files": sorted(gofmt_files),
            "vet_pkgs": vet_pkgs,
            "goimpact": goimpact_used,
        },
        "web": {
            "run": web_run,
            "mode": web_mode,
            "related_files": web_related_out,
            "test_files": web_test_out,
            "boundary_files": web_boundary_out,
            "typecheck": web_typecheck,
            "build": web_build,
            "reasons": web_all_reasons or web_reasons,
        },
        "e2e": {
            "run": e2e_run,
            "affected": e2e_affected,
            "skipped_by_flag": e2e_skipped,
            "all": e2e_all,
            "specs": e2e_specs,
            "spec_reasons": {k: e2e_spec_reasons[k] for k in e2e_specs},
            "reasons": e2e_all_reasons if e2e_all else [f"{k} ({', '.join(e2e_spec_reasons[k])})" for k in e2e_specs],
        },
    }


def format_text(plan: dict[str, Any]) -> str:
    lines: list[str] = []
    changes = plan["changes"]
    lines.append(f"Test plan against {plan['base_label']} ({len(changes)} changed file(s)):")
    for ch in changes[:20]:
        if ch["status"] in ("R", "C"):
            lines.append(f"  {ch['status']} {ch['old_path']} -> {ch['path']}")
        else:
            lines.append(f"  {ch['status']} {ch['path']}")
    if len(changes) > 20:
        lines.append(f"  ... (+{len(changes) - 20} more)")

    if plan["empty"]:
        lines.append("")
        if not changes:
            lines.append("No uncommitted changes against HEAD (use BASE=main for branch commits, or PKG=... for targeted Go tests).")
        else:
            lines.append("No tests required for these changes.")
        return "\n".join(lines)

    lines.append("")
    lines.append("Selected checks:")
    if plan["docs"]["run"]:
        lines.append(f"  - Docs: python3 tests/check-docs.py ({'; '.join(plan['docs']['reasons'])})")
    if plan["infra"]["run"]:
        lines.append(f"  - Infra: bash tests/test-infra.sh ({'; '.join(plan['infra']['reasons'])})")

    go = plan["go"]
    if go["run"]:
        race_pkgs = [p for p in go["packages"] if p["race"]]
        std_pkgs = [p for p in go["packages"] if not p["race"]]
        if go["full"]:
            race_label = "race" if go["mode"] == "test-race" else "standard"
            race_note = "; ".join(go["race_reasons"]) if go["race_reasons"] else "no concurrency or session-lifecycle changes"
            lines.append(f"  - Go ({race_label} — {race_note}):")
            lines.append(f"      ./... (all packages; {'; '.join(go['full_reasons'])})")
        elif not go["packages"]:
            lines.append(f"  - Go (gofmt only — {len(go['gofmt_files'])} file(s), no semantic Go test impact)")
        else:
            engine = "AST" if go.get("goimpact") else "package"
            summary = f"{len(race_pkgs)} race, {len(std_pkgs)} std"
            lines.append(f"  - Go ({engine}: {summary}):")
            for p in go["packages"]:
                tags = ["race" if p["race"] else "std"]
                if p["mode"] == "focused":
                    if p.get("total_tests"):
                        tags.append(f"focused {p['test_count']}/{p['total_tests']}")
                    else:
                        tags.append(f"focused {p['test_count']}")
                if p.get("cacheable") and p["mode"] != "focused":
                    tags.append("cached-ok")
                reason_str = "; ".join(p["reasons"])
                if p["race"] and p["race_reasons"]:
                    reason_str = f"{reason_str}; race: {'; '.join(p['race_reasons'])}" if reason_str else f"race: {'; '.join(p['race_reasons'])}"
                lines.append(f"      {p['pkg']} [{', '.join(tags)}] ({reason_str})")

    if plan["first_run"]["run"]:
        lines.append(f"  - First-run: bash tests/first-run.sh ({'; '.join(plan['first_run']['reasons'])})")

    web = plan["web"]
    if web["run"]:
        lines.append("  - Web:")
        if web["mode"] == "all":
            lines.append(f"      npm test (all unit tests; {'; '.join(web['reasons'])})")
        elif web["mode"] == "related":
            extra = f" + {' '.join(web['test_files'])}" if web["test_files"] else ""
            scope = f" [boundary: {len(web['boundary_files'])} file(s)]" if web["boundary_files"] else ""
            lines.append(f"      vitest related {' '.join(web['related_files'])}{extra}{scope}")
        elif web["mode"] == "files":
            scope = f" [boundary: {len(web['boundary_files'])} file(s)]" if web["boundary_files"] else ""
            lines.append(f"      vitest run {' '.join(web['test_files'])}{scope} ({'; '.join(web['reasons'])})")
        if web["typecheck"]:
            lines.append("      npm run typecheck (TS/Vue source or config changed)")

    e2e = plan["e2e"]
    if e2e["run"]:
        if e2e["all"]:
            lines.append(f"  - Web E2E: all specs ({'; '.join(e2e['reasons'])})")
        else:
            lines.append(f"  - Web E2E ({len(e2e['specs'])} spec(s)):")
            for spec in e2e["specs"]:
                lines.append(f"      {spec} ({'; '.join(e2e['spec_reasons'][spec])})")
    elif e2e["skipped_by_flag"]:
        hint = "all specs" if e2e["all"] else " ".join(e2e["specs"])
        lines.append(f"  - Web E2E: skipped by E2E=0 (affected: {hint})")

    skipped: list[str] = []
    if not plan["docs"]["run"]:
        skipped.append("Docs")
    if not plan["infra"]["run"]:
        skipped.append("Infra")
    if not go["run"]:
        skipped.append("Go")
    if not plan["first_run"]["run"]:
        skipped.append("First-run")
    if not web["run"]:
        skipped.append("Web unit")
    if not e2e["affected"]:
        skipped.append("Web E2E")
    if skipped:
        lines.append("")
        lines.append(f"Skipped (unaffected): {', '.join(skipped)}")

    return "\n".join(lines)


def format_github_output(plan: dict[str, Any]) -> str:
    b = lambda v: "true" if v else "false"
    rows = [
        f"full={b(plan['full_repo'])}",
        f"docs={b(plan['docs']['run'])}",
        f"infra={b(plan['infra']['run'])}",
        f"go={b(plan['go']['run'] or plan['infra']['run'] or plan['first_run']['run'])}",
        f"first_run={b(plan['first_run']['run'])}",
        f"web={b(plan['web']['run'] or plan['e2e']['run'])}",
        f"web_build={b(plan['web']['build'])}",
        f"e2e={b(plan['e2e']['run'])}",
        f"e2e_all={b(plan['e2e']['all'])}",
        f"e2e_specs={' '.join(plan['e2e']['specs'])}",
    ]
    return "\n".join(rows)


def format_shell(plan: dict[str, Any]) -> str:
    lines: list[str] = []

    def emit(name: str, val: Any) -> None:
        if isinstance(val, bool):
            lines.append(f"{name}={'true' if val else 'false'}")
        elif isinstance(val, list):
            lines.append(f"{name}=(" + " ".join(shlex.quote(str(x)) for x in val) + ")")
        else:
            lines.append(f"{name}={shlex.quote(str(val))}")

    go_pkgs = plan["go"]["packages"]
    std_whole = [p["pkg"] for p in go_pkgs if not p["race"] and p["mode"] != "focused" and not p.get("cacheable")]
    std_cache = [p["pkg"] for p in go_pkgs if not p["race"] and p["mode"] != "focused" and p.get("cacheable")]
    race_whole = [p["pkg"] for p in go_pkgs if p["race"] and p["mode"] != "focused"]
    std_focused_pkgs = [p["pkg"] for p in go_pkgs if not p["race"] and p["mode"] == "focused"]
    std_focused_pats = [p["run_pattern"] for p in go_pkgs if not p["race"] and p["mode"] == "focused"]
    race_focused_pkgs = [p["pkg"] for p in go_pkgs if p["race"] and p["mode"] == "focused"]
    race_focused_pats = [p["run_pattern"] for p in go_pkgs if p["race"] and p["mode"] == "focused"]

    emit("plan_empty", plan["empty"])
    emit("run_docs", plan["docs"]["run"])
    emit("run_infra", plan["infra"]["run"])
    emit("run_first_run", plan["first_run"]["run"])
    emit("run_go", plan["go"]["run"])
    emit("go_full", plan["go"]["full"])
    emit("go_mode", plan["go"]["mode"])
    emit("go_whole_pkgs", [x["pkg"] for x in go_pkgs])
    emit("go_std_whole_pkgs", std_whole)
    emit("go_std_cache_pkgs", std_cache)
    emit("go_race_whole_pkgs", race_whole)
    emit("go_std_focused_pkgs", std_focused_pkgs)
    emit("go_std_focused_pats", std_focused_pats)
    emit("go_race_focused_pkgs", race_focused_pkgs)
    emit("go_race_focused_pats", race_focused_pats)
    emit("go_gofmt_files", plan["go"]["gofmt_files"])
    emit("go_vet_pkgs", plan["go"]["vet_pkgs"])
    emit("run_web", plan["web"]["run"])
    emit("web_mode", plan["web"]["mode"])
    emit("web_related_files", plan["web"]["related_files"])
    emit("web_test_files", plan["web"]["test_files"])
    emit("web_boundary_files", plan["web"]["boundary_files"])
    emit("web_typecheck", plan["web"]["typecheck"])
    emit("web_build", plan["web"]["build"])
    emit("run_e2e", plan["e2e"]["run"])
    emit("e2e_all", plan["e2e"]["all"])
    emit("e2e_specs", plan["e2e"]["specs"])
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Compute minimal Mogu test plan from Git diff.")
    parser.add_argument("--root", default=str(Path(__file__).resolve().parents[1]))
    parser.add_argument("--base", default="")
    parser.add_argument("--range", dest="git_range", default="")
    parser.add_argument("--race", choices=("auto", "0", "1"), default="auto")
    parser.add_argument("--e2e", choices=("auto", "0", "1"), default="auto")
    parser.add_argument("--no-go-list", action="store_true")
    parser.add_argument("--format", choices=("text", "json", "github-output", "shell"), default="text")
    parser.add_argument("--summary-file", default="")
    args = parser.parse_args(argv)

    root = Path(args.root).resolve()
    try:
        label, changes, missing_head = collect_git_changes(
            root, args.base or None, args.git_range or None
        )
    except RuntimeError as exc:
        print(f"test-plan: {exc}", file=sys.stderr)
        return 2

    diff_base = "" if missing_head else resolve_diff_base(root, args.base or None, args.git_range or None)
    plan = build_plan(
        root,
        changes,
        label,
        missing_head=missing_head,
        race_opt=args.race,
        e2e_opt=args.e2e,
        skip_go_list=args.no_go_list,
        diff_base=diff_base,
        git_range=args.git_range,
    )

    if args.summary_file:
        text = format_text(plan)
        with Path(args.summary_file).open("a", encoding="utf-8") as fh:
            fh.write(text + "\n")
        print(text, file=sys.stderr)

    if args.format == "json":
        print(json.dumps(plan, indent=2))
    elif args.format == "github-output":
        print(format_github_output(plan))
    elif args.format == "shell":
        if not args.summary_file:
            print(format_text(plan), file=sys.stderr)
        print(format_shell(plan))
    else:
        print(format_text(plan))
    return 0


if __name__ == "__main__":
    sys.exit(main())
