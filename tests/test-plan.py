#!/usr/bin/env python3
"""Compute a minimal, conservative test plan from Git changes.

Used by both local `make test` (via tests/test-changed.sh) and CI PR jobs
(.github/workflows/ci.yml) so local and CI share one selection engine.
"""

from __future__ import annotations

import argparse
from collections import defaultdict, deque
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
from typing import Any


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
    "internal/daemon/backend/pi/pirpc",
    "internal/daemon/backend/codex/rpc",
    "internal/daemon/backend/agy",
    "internal/daemon/backend/agy/store",
    "internal/client",
    "internal/secure",
)

# Session-lifecycle files inside multi-concern packages.
RACE_FILE_PATTERNS = (
    re.compile(
        r"^internal/daemon/(?:server|handle|binding(?:_[^/]+)?|idle|logical(?:_[^/]+)?|"
        r"route_[^/]+|native_handoff|turn_reconcile|input_queue|"
        r"interaction|projection|reload|requests)\.go$"
    ),
    re.compile(r"^internal/daemon/backend/pi/(?:binding|dialog|driver|idle_proof|live_history|mcp)\.go$"),
    re.compile(r"^internal/daemon/backend/codex/(?:binding|compact|delete|dialogs|driver|mcp|turn_evidence)\.go$"),
)

# Concurrency primitives detected in changed Go code (comments/strings stripped).
CONCURRENCY_RE = re.compile(
    r"\bsync\.(?:Mutex|RWMutex|WaitGroup|Cond|Once|Map|Pool)\b"
    r"|\bsync/atomic\b"
    r"|\batomic\.(?:Bool|Int\d*|Uint\d*|Pointer|Value|Add|Load|Store|Swap|CompareAndSwap)\w*\b"
    r"|\bgo\s+(?:func\b|[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*\s*\()"
    r"|\bmake\s*\(\s*chan\b"
    r"|\.(?:wg|ops)\.Go\("
    r"|\.(?:R?Lock|Unlock)\("
)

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

# Standalone integration/dev helper scripts under tests/ that do not alter core test harness behavior.
STANDALONE_TEST_SCRIPTS = {
    "tests/dev.sh",
    "tests/context-preview.sh",
    "tests/multi-backend-e2e.sh",
}

# Non-code metadata files that do not require running tests.
NOOP_METADATA_EXACT = {
    ".gitignore",
    ".gitattributes",
    ".editorconfig",
}

GO_STRIP_RE = re.compile(
    r'//[^\n]*|/\*[\s\S]*?\*/|"(?:\\.|[^"\\])*"|`[^`]*`|\'(?:\\.|[^\'\\])*\''
)
GO_FUNC_RE = re.compile(r"^func\s+([A-Za-z_]\w*)\s*[\[(]", re.M)
GO_METHOD_RE = re.compile(r"^func\s+\([^)]*\*?([A-Za-z_]\w*)\)\s+([A-Za-z_]\w*)\s*[\[(]", re.M)
GO_TYPE_RE = re.compile(r"^type\s+([A-Za-z_]\w*)\b", re.M)
GO_VAR_CONST_SINGLE_RE = re.compile(r"^(?:var|const)\s+([A-Za-z_]\w*)\b", re.M)
GO_TEST_FUNC_RE = re.compile(r"^func\s+((?:Test|Fuzz|Example)(?:[A-Z0-9_][A-Za-z0-9_]*)?)\s*\(", re.M)
GO_IDENT_RE = re.compile(r"\b[A-Za-z_]\w*\b")
GO_PROTO_SYM_RE = re.compile(r"\bproto\.(?:Method|Event)[A-Z]\w*\b")

GENERIC_METHODS = frozenset({"String", "Error", "Close", "Init", "Update", "View"})
IGNORED_DECLS = frozenset({"init", "TestMain", "_", "main"})
LARGE_PKG_MIN_TEST_FILES = 15
MAX_PROD_CALLERS_FOR_FOCUS = 3
MAX_FOCUS_FILE_RATIO = 0.35
MAX_TEST_ONLY_FILE_RATIO = 0.40


def add_reason(target: list[str], reason: str) -> None:
    if reason and reason not in target:
        target.append(reason)


def strip_go_comments_and_strings(src: str) -> str:
    return GO_STRIP_RE.sub(" ", src)


def is_buildable_go_dir(root: Path, rel_dir: str) -> bool:
    if not rel_dir:
        return any(root.glob("*.go"))
    parts = rel_dir.split("/")
    for part in parts:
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


def package_matches_race_prefix(pkg_dir: str) -> bool:
    for prefix in RACE_PACKAGE_PREFIXES:
        if pkg_dir == prefix or pkg_dir.startswith(prefix + "/"):
            return True
    return False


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
                clean = strip_go_comments_and_strings(p.read_text(encoding="utf-8", errors="ignore"))
            except OSError:
                return f"unreadable Go file {path}"
            if CONCURRENCY_RE.search(clean):
                return f"concurrency primitives in {path}"
    return None


def map_web_e2e(path: str) -> tuple[bool, list[str]]:
    """Return (all_e2e, specs) for a Web file path."""
    if path in (
        "web/package.json",
        "web/package-lock.json",
        "web/vite.config.ts",
        "web/tsconfig.json",
        "web/index.html",
        "web/scripts/e2e.sh",
        "web/scripts/e2e-schedule.sh",
        "web/src/main.ts",
    ):
        return True, []
    if path.startswith("web/e2e/"):
        if path.endswith(".spec.mjs"):
            return False, [path.removeprefix("web/")]
        if path.endswith(".mjs"):
            return True, []
        return False, []
    if is_web_test_file(path) or path.startswith("web/tests/"):
        return False, []
    if path.startswith("web/src/ext/"):
        return True, []
    if path.startswith("web/public/"):
        return False, ["e2e/smoke.spec.mjs"]
    if path.startswith("web/src/features/sidebar/"):
        name = os.path.basename(path)
        if name in ("ResumeDialog.vue", "actions.ts"):
            return False, ["e2e/sidebar.spec.mjs", "e2e/archive.spec.mjs", "e2e/mobile-nav.spec.mjs"]
        if name.startswith("Worktree") or name == "history.ts":
            return False, ["e2e/worktrees.spec.mjs", "e2e/sidebar.spec.mjs"]
        return False, ["e2e/sidebar.spec.mjs", "e2e/mobile-nav.spec.mjs"]
    if path.startswith("web/src/features/composer/"):
        name = os.path.basename(path)
        if name in ("ContextDialog.vue", "HeaderStatus.vue"):
            return False, ["e2e/context.spec.mjs", "e2e/composer.spec.mjs"]
        if name.startswith(("Route", "Model")) or name == "models.ts":
            return False, ["e2e/composer.spec.mjs", "e2e/multi-backend.spec.mjs"]
        return False, ["e2e/composer.spec.mjs", "e2e/mobile-composer.spec.mjs"]
    if path.startswith("web/src/features/transcript/"):
        return False, ["e2e/transcript.spec.mjs", "e2e/thoughts.spec.mjs"]
    if path.startswith("web/src/features/daemons/"):
        return False, ["e2e/daemons.spec.mjs"]
    if path.startswith("web/src/features/dashboard/"):
        if os.path.basename(path) == "WorktreeWidget.vue":
            return False, ["e2e/dashboard.spec.mjs", "e2e/worktrees.spec.mjs"]
        return False, ["e2e/dashboard.spec.mjs"]
    if path.startswith(("web/src/features/dialogs/", "web/src/features/notices/")):
        return False, ["e2e/dialogs.spec.mjs"]
    if path.startswith("web/src/features/plugins/"):
        name = os.path.basename(path)
        if name in ("SessionSummary.vue", "SummaryPin.vue", "summaryState.ts"):
            return False, ["e2e/summary.spec.mjs", "e2e/plugin-actions.spec.mjs"]
        if name in ("ToolViewPage.vue", "toolView.ts"):
            return False, ["e2e/worker.spec.mjs", "e2e/tools.spec.mjs", "e2e/plugin-actions.spec.mjs"]
        return False, ["e2e/plugin-actions.spec.mjs", "e2e/summary.spec.mjs"]
    if path.startswith("web/src/features/tools/"):
        return False, ["e2e/tools.spec.mjs", "e2e/worker.spec.mjs"]
    if path.startswith("web/src/features/inspector/"):
        return False, ["e2e/tools.spec.mjs", "e2e/file-preview.spec.mjs", "e2e/worker.spec.mjs"]
    if path.startswith("web/src/features/settings/"):
        name = os.path.basename(path)
        if name == "AppearanceSection.vue":
            return False, ["e2e/themes.spec.mjs", "e2e/thoughts.spec.mjs", "e2e/shell.spec.mjs"]
        if name.startswith("Theme"):
            return False, ["e2e/themes.spec.mjs"]
        return False, ["e2e/dashboard.spec.mjs", "e2e/themes.spec.mjs"]
    if path.startswith("web/src/styles/"):
        return False, ["e2e/themes.spec.mjs"]
    if path.startswith("web/src/features/fork/"):
        return False, ["e2e/worker.spec.mjs", "e2e/transcript.spec.mjs", "e2e/sidebar.spec.mjs"]
    if path.startswith("web/src/features/handoff/"):
        return False, ["e2e/multi-backend.spec.mjs"]
    if path.startswith("web/src/shell/"):
        if os.path.basename(path) == "HeaderMenu.vue":
            return False, ["e2e/shell.spec.mjs", "e2e/archive.spec.mjs", "e2e/mobile-nav.spec.mjs"]
        return False, ["e2e/shell.spec.mjs", "e2e/viewport.spec.mjs"]
    if path.startswith("web/src/protocol/"):
        name = os.path.basename(path)
        if name in ("secure.mjs", "secure.d.mts", "auth.ts"):
            return False, ["e2e/secure.spec.mjs", "e2e/smoke.spec.mjs", "e2e/daemons.spec.mjs"]
        return False, ["e2e/smoke.spec.mjs", "e2e/secure.spec.mjs", "e2e/transcript.spec.mjs", "e2e/journey.spec.mjs"]
    if path.startswith("web/src/stores/"):
        name = os.path.basename(path)
        if name == "worktrees.ts":
            return False, ["e2e/worktrees.spec.mjs"]
        if name in ("daemons.ts", "daemon.ts"):
            return False, ["e2e/daemons.spec.mjs", "e2e/smoke.spec.mjs"]
        if name == "dashboard.ts":
            return False, ["e2e/dashboard.spec.mjs"]
        if name == "pluginWidgets.ts":
            return False, ["e2e/plugin-actions.spec.mjs", "e2e/summary.spec.mjs"]
        if name in ("routes.ts", "modelPreviews.ts"):
            return False, ["e2e/multi-backend.spec.mjs", "e2e/composer.spec.mjs"]
        if name == "prefs.ts":
            return False, ["e2e/themes.spec.mjs", "e2e/thoughts.spec.mjs", "e2e/shell.spec.mjs"]
        if name in ("active.ts", "activeCache.ts"):
            return False, ["e2e/sidebar.spec.mjs", "e2e/daemons.spec.mjs"]
        if name in ("attachments.ts", "queuedInput.ts"):
            return False, ["e2e/composer.spec.mjs"]
        return False, ["e2e/smoke.spec.mjs", "e2e/sidebar.spec.mjs", "e2e/transcript.spec.mjs"]
    if path.startswith("web/src/lib/"):
        name = os.path.basename(path)
        if name == "fileLinks.ts":
            return False, ["e2e/file-preview.spec.mjs", "e2e/transcript.spec.mjs"]
        if name in ("markdown.ts", "highlight.ts", "codemode.ts"):
            return False, ["e2e/transcript.spec.mjs", "e2e/shell.spec.mjs"]
        if name in ("pairing.ts", "daemonurl.ts"):
            return False, ["e2e/secure.spec.mjs", "e2e/daemons.spec.mjs"]
        if name in ("viewport.ts", "scroll.ts"):
            return False, ["e2e/viewport.spec.mjs", "e2e/transcript.spec.mjs", "e2e/mobile-composer.spec.mjs"]
        if name == "images.ts":
            return False, ["e2e/composer.spec.mjs", "e2e/transcript.spec.mjs"]
        if name == "quota.ts":
            return False, ["e2e/dashboard.spec.mjs", "e2e/sidebar.spec.mjs"]
        if name in ("recent.ts", "sweep.ts", "working.ts"):
            return False, ["e2e/sidebar.spec.mjs", "e2e/archive.spec.mjs"]
        if name == "toolStatus.ts":
            return False, ["e2e/tools.spec.mjs", "e2e/worker.spec.mjs"]
        return False, ["e2e/smoke.spec.mjs", "e2e/journey.spec.mjs"]
    if path.startswith("web/src/ui/"):
        name = os.path.basename(path)
        if name == "Markdown.vue":
            return False, ["e2e/transcript.spec.mjs", "e2e/shell.spec.mjs"]
        if name.startswith("Tool"):
            return False, ["e2e/tools.spec.mjs", "e2e/worker.spec.mjs"]
        return False, ["e2e/smoke.spec.mjs", "e2e/journey.spec.mjs"]
    if path.startswith("web/src/"):
        return False, ["e2e/smoke.spec.mjs", "e2e/journey.spec.mjs"]
    return False, []


def map_go_e2e(path: str) -> list[str]:
    """Return affected browser E2E specs for non-test Go / backend / plugin paths."""
    if is_go_test_file(path):
        return []
    if path.startswith("examples/plugins/") and path.endswith(".lua"):
        name = os.path.basename(path)
        if name == "context.lua":
            return ["e2e/context.spec.mjs"]
        if name == "worker.lua":
            return ["e2e/worker.spec.mjs", "e2e/journey.spec.mjs"]
        if name == "updatePlan.lua":
            return ["e2e/tools.spec.mjs", "e2e/plugin-actions.spec.mjs"]
        return ["e2e/plugin-actions.spec.mjs"]
    if path == "internal/daemon/worktrees.go":
        return ["e2e/worktrees.spec.mjs"]
    if path.startswith("internal/daemon/fs_preview"):
        return ["e2e/file-preview.spec.mjs"]
    if path.startswith("internal/daemon/pairing") or path.startswith("internal/secure/") or path == "internal/proto/pairing.go":
        return ["e2e/secure.spec.mjs"]
    if path == "internal/daemon/context_usage.go":
        return ["e2e/context.spec.mjs"]
    if path.startswith("internal/daemon/dashboard"):
        return ["e2e/dashboard.spec.mjs"]
    if path == "internal/daemon/session_summary.go":
        return ["e2e/summary.spec.mjs"]
    if path.startswith(("internal/daemon/plugin", "internal/daemon/plugins.go")):
        return ["e2e/plugin-actions.spec.mjs", "e2e/summary.spec.mjs"]
    if path.startswith((
        "internal/daemon/toolview/",
        "internal/daemon/backend/tooldefs/",
        "internal/daemon/session_tool_view.go",
        "internal/daemon/tool_",
    )):
        return ["e2e/tools.spec.mjs", "e2e/worker.spec.mjs"]
    if path == "internal/daemon/logical_delete.go":
        return ["e2e/archive.spec.mjs", "e2e/sidebar.spec.mjs"]
    if path.startswith("internal/daemon/backend/codex/"):
        return ["e2e/codex-live.spec.mjs", "e2e/multi-backend.spec.mjs"]
    if path.startswith("internal/daemon/handoff/") or path in (
        "internal/daemon/native_handoff.go",
        "internal/daemon/route_models.go",
    ):
        return ["e2e/multi-backend.spec.mjs"]
    if path in ("internal/daemon/route_dialog.go", "internal/daemon/interaction.go",
                "internal/daemon/directory_trust.go", "internal/daemon/notification.go"):
        return ["e2e/dialogs.spec.mjs"]
    if path == "internal/daemon/route_fork.go":
        return ["e2e/worker.spec.mjs", "e2e/transcript.spec.mjs"]
    if path in ("internal/daemon/route_history.go", "internal/daemon/history.go",
                "internal/daemon/projection.go", "internal/daemon/stream_display.go"):
        return ["e2e/transcript.spec.mjs"]
    if path in ("internal/daemon/route_send.go", "internal/daemon/input_queue.go",
                "internal/daemon/route_state.go", "internal/daemon/route_commands.go",
                "internal/daemon/route_compact.go", "internal/daemon/files.go"):
        return ["e2e/composer.spec.mjs"]
    if path in ("internal/daemon/projects.go", "internal/daemon/indexed_titles.go",
                "internal/daemon/route_catalog.go", "internal/daemon/route_rename.go"):
        return ["e2e/sidebar.spec.mjs"]
    if path.startswith(("internal/daemon/usage", "internal/daemon/quota/")):
        return ["e2e/dashboard.spec.mjs", "e2e/sidebar.spec.mjs"]
    if path.startswith(("internal/proto/", "internal/view/", "cmd/mogud/")) or path in (
        "internal/daemon/server.go",
        "internal/daemon/handle.go",
    ):
        return ["e2e/smoke.spec.mjs", "e2e/journey.spec.mjs"]
    if path.startswith("internal/daemon/"):
        return ["e2e/smoke.spec.mjs"]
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


def extract_block_decls(clean: str) -> set[str]:
    names: set[str] = set()
    block_re = re.compile(r"^(?:var|const)\s*\(([\s\S]*?)^\)", re.M)
    entry_re = re.compile(r"^\s*([A-Za-z_]\w*)\b", re.M)
    for blk in block_re.finditer(clean):
        for m in entry_re.finditer(blk.group(1)):
            names.add(m.group(1))
    return names


def parse_go_file(path: Path) -> dict[str, Any]:
    raw = path.read_text(encoding="utf-8", errors="ignore")
    clean = strip_go_comments_and_strings(raw)
    idents = set(GO_IDENT_RE.findall(clean))
    funcs = set(GO_FUNC_RE.findall(clean))
    types = set(GO_TYPE_RE.findall(clean))
    vars_consts = set(GO_VAR_CONST_SINGLE_RE.findall(clean)) | extract_block_decls(clean)
    methods = set(GO_METHOD_RE.findall(clean))  # (recv_type, method_name)
    has_init = "init" in funcs or "TestMain" in funcs
    decls = (funcs | types | vars_consts) - IGNORED_DECLS
    method_names = {m for _, m in methods if m not in GENERIC_METHODS and m not in IGNORED_DECLS and len(m) >= 3}
    test_funcs = [m for m in GO_TEST_FUNC_RE.findall(clean) if m != "TestMain"]
    # Keep helper decls in test files separate from Test*/Fuzz*/Example*/Benchmark*.
    helper_decls = {
        s
        for s in (decls | method_names)
        if len(s) >= 3 and not s.startswith(("Test", "Fuzz", "Example", "Benchmark"))
    }
    proto_syms = set(GO_PROTO_SYM_RE.findall(raw))
    return {
        "raw": raw,
        "idents": idents,
        "decls": {s for s in decls if len(s) >= 3},
        "methods": methods,
        "method_names": method_names,
        "helper_decls": helper_decls,
        "has_init": has_init,
        "test_funcs": test_funcs,
        "has_real_test": any(t.startswith(("Test", "Fuzz")) for t in test_funcs),
        "proto_syms": proto_syms,
    }


def stem_prefixes(filename: str) -> set[str]:
    base = filename.removesuffix(".go")
    prefixes = {base}
    if base.endswith("s") and len(base) > 4:
        prefixes.add(base[:-1])
    for suffix in ("_unix", "_other", "_linux", "_darwin", "_windows", "_data"):
        if base.endswith(suffix) and len(base) > len(suffix) + 2:
            stripped = base[: -len(suffix)]
            prefixes.add(stripped)
            if stripped.endswith("s") and len(stripped) > 4:
                prefixes.add(stripped[:-1])
    return prefixes


def file_matches_prefixes(test_filename: str, prefixes: set[str]) -> bool:
    tbase = test_filename.removesuffix("_test.go")
    return any(tbase == p or tbase.startswith(p + "_") for p in prefixes)


def file_references_symbols(target_info: dict[str, Any], decl_info: dict[str, Any]) -> bool:
    if decl_info["decls"] & target_info["idents"]:
        return True
    if decl_info["method_names"] & target_info["idents"]:
        return True
    return False


def focus_go_package(
    root: Path,
    pkg_dir: str,
    entries: list[dict[str, Any]],
) -> tuple[dict[str, Any] | None, str]:
    """Try to narrow a directly changed Go package to specific test functions.

    Returns (focused_spec_or_None, reason). Returns None whenever narrowing is
    unsafe or unnecessary so the caller conservatively runs the whole package.
    """
    pkg_path = root / pkg_dir
    if not pkg_path.is_dir():
        return None, "package directory missing"
    all_go = sorted(pkg_path.glob("*.go"))
    test_files = [p for p in all_go if p.name.endswith("_test.go")]
    prod_files = [p for p in all_go if not p.name.endswith("_test.go")]
    if not test_files:
        return None, "package has no test files"

    # Never narrow if any non-Go resource changed or any Go file was deleted.
    for e in entries:
        if e.get("deleted") or not e["path"].endswith(".go") or os.path.dirname(e["path"]) != pkg_dir:
            return None, f"package-wide change ({e['path']})"

    changed_paths = [root / e["path"] for e in entries]
    if not all(p.is_file() for p in changed_paths):
        return None, "missing changed file on disk"

    test_only = all(p.name.endswith("_test.go") for p in changed_paths)
    # Small packages already run whole in <1s; only narrow large packages for prod changes.
    if not test_only and len(test_files) < LARGE_PKG_MIN_TEST_FILES:
        return None, f"small package ({len(test_files)} test files); running whole package"

    parsed: dict[Path, dict[str, Any]] = {}
    for p in all_go:
        try:
            parsed[p] = parse_go_file(p)
        except OSError:
            return None, f"failed to parse {p.name}"

    if test_only:
        for p in changed_paths:
            if parsed[p]["has_init"]:
                return None, f"{p.name} defines init/TestMain"
        selected: set[Path] = set(changed_paths)
        queue: deque[Path] = deque(changed_paths)
        while queue:
            cur = queue.popleft()
            helpers = parsed[cur]["helper_decls"]
            if not helpers:
                continue
            for tf in test_files:
                if tf not in selected and (helpers & parsed[tf]["idents"]):
                    selected.add(tf)
                    queue.append(tf)

        # Every explicitly changed test file must either have its own Test/Fuzz or affect a peer test file.
        for p in changed_paths:
            if not parsed[p]["has_real_test"] and len(selected) == len(changed_paths):
                return None, f"{p.name} has no Test/Fuzz and no detected test consumers"
        if len(selected) > len(test_files) * MAX_TEST_ONLY_FILE_RATIO and len(selected) > 4:
            return None, f"shared test helpers affect {len(selected)}/{len(test_files)} test files"

        names: list[str] = []
        seen_names: set[str] = set()
        has_real = False
        for tf in sorted(selected):
            has_real = has_real or parsed[tf]["has_real_test"]
            for fn in parsed[tf]["test_funcs"]:
                if fn not in seen_names:
                    seen_names.add(fn)
                    names.append(fn)
        if not has_real or not names:
            return None, "no runnable Test/Fuzz functions found"
        pattern = f"^({'|'.join(names)})$"
        matched_names = ", ".join(p.name for p in sorted(selected)[:4])
        if len(selected) > 4:
            matched_names += f" (+{len(selected) - 4} more)"
        return {
            "pkg": f"./{pkg_dir}",
            "pattern": pattern,
            "test_count": len(names),
            "file_count": len(selected),
            "reasons": [f"test-only edit matched {len(names)} test(s) in {matched_names}"],
        }, "focused"

    # Prod file(s) changed in a large package: check blast radius conservatively.
    changed_prod = [p for p in changed_paths if not p.name.endswith("_test.go")]
    changed_tests = [p for p in changed_paths if p.name.endswith("_test.go")]
    matched_tfiles: set[Path] = set(changed_tests)

    for p in changed_tests:
        if parsed[p]["has_init"]:
            return None, f"{p.name} defines init/TestMain"

    for pf in changed_prod:
        info = parsed[pf]
        if info["has_init"]:
            return None, f"{pf.name} defines init()"
        prod_callers = [other for other in prod_files if other != pf and file_references_symbols(parsed[other], info)]
        if len(prod_callers) > MAX_PROD_CALLERS_FOR_FOCUS:
            return None, f"{pf.name} is referenced by {len(prod_callers)} prod files; running whole package"

        prefixes = stem_prefixes(pf.name)
        for tf in test_files:
            if file_matches_prefixes(tf.name, prefixes) or file_references_symbols(parsed[tf], info):
                matched_tfiles.add(tf)
        if info["proto_syms"] and len(info["proto_syms"]) <= 6:
            for tf in test_files:
                if info["proto_syms"] & parsed[tf]["proto_syms"]:
                    matched_tfiles.add(tf)
        # Also include tests for immediate non-hub callers.
        for caller in prod_callers:
            cinfo = parsed[caller]
            caller_callers = [o for o in prod_files if o != caller and file_references_symbols(parsed[o], cinfo)]
            if len(caller_callers) <= MAX_PROD_CALLERS_FOR_FOCUS:
                cprefixes = stem_prefixes(caller.name)
                for tf in test_files:
                    if file_matches_prefixes(tf.name, cprefixes) or file_references_symbols(parsed[tf], cinfo):
                        matched_tfiles.add(tf)

    if not matched_tfiles:
        return None, "no matching tests found for changed prod file(s); running whole package"
    if len(matched_tfiles) > len(test_files) * MAX_FOCUS_FILE_RATIO:
        return None, f"matched {len(matched_tfiles)}/{len(test_files)} test files; running whole package"

    names = []
    seen_names = set()
    has_real = False
    for tf in sorted(matched_tfiles):
        has_real = has_real or parsed[tf]["has_real_test"]
        for fn in parsed[tf]["test_funcs"]:
            if fn not in seen_names:
                seen_names.add(fn)
                names.append(fn)
    if not has_real or not names:
        return None, "no runnable Test/Fuzz functions in matched test files"

    pattern = f"^({'|'.join(names)})$"
    src_names = ", ".join(p.name for p in sorted(changed_paths)[:3])
    matched_names = ", ".join(p.name for p in sorted(matched_tfiles)[:4])
    if len(matched_tfiles) > 4:
        matched_names += f" (+{len(matched_tfiles) - 4} more)"
    return {
        "pkg": f"./{pkg_dir}",
        "pattern": pattern,
        "test_count": len(names),
        "file_count": len(matched_tfiles),
        "reasons": [f"changed {src_names} -> matched {len(names)} test(s) in {matched_names}"],
    }, "focused"


def expand_go_revdeps(root: Path, seed_pkgs: list[str]) -> tuple[dict[str, list[str]], bool]:
    """Return ({revdep_pkg: [seed_pkg, ...]}, failed)."""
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
            '{{.ImportPath}}\t{{len .TestGoFiles}} {{len .XTestGoFiles}}\t{{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}',
            "./...",
        ],
        cwd=root,
        capture_output=True,
        text=True,
    )
    if proc.returncode != 0:
        return {}, True

    rdeps: dict[str, set[str]] = defaultdict(set)
    has_tests: dict[str, bool] = {}
    for line in proc.stdout.splitlines():
        parts = line.split("\t")
        if len(parts) < 3:
            continue
        pkg, counts, deps = parts[0], parts[1].split(), parts[2].split()
        has_tests[pkg] = any(int(c) > 0 for c in counts)
        for dep in deps:
            if dep == module or dep.startswith(module + "/"):
                rdeps[dep].add(pkg)

    seed_set = {f"{module}/{p.removeprefix('./')}" for p in seed_pkgs}
    reasons: dict[str, list[str]] = defaultdict(list)
    for seed in sorted(seed_pkgs):
        seed_imp = f"{module}/{seed.removeprefix('./')}"
        seen = {seed_imp}
        q = deque([seed_imp])
        while q:
            cur = q.popleft()
            for nxt in sorted(rdeps.get(cur, ())):
                if nxt in seen:
                    continue
                seen.add(nxt)
                q.append(nxt)
                if nxt not in seed_set and has_tests.get(nxt) and nxt.startswith(module + "/"):
                    rel = "./" + nxt[len(module) + 1 :]
                    add_reason(reasons[rel], f"reverse dependency of {seed}")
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
) -> dict[str, Any]:
    docs_reasons: list[str] = []
    infra_reasons: list[str] = []
    first_run_reasons: list[str] = []
    full_go_reasons: list[str] = []
    race_reasons: list[str] = []
    full_repo = False

    # Go tracking
    pkg_entries: dict[str, list[dict[str, Any]]] = defaultdict(list)
    pkg_reasons: dict[str, list[str]] = defaultdict(list)
    prod_changed_pkgs: set[str] = set()
    go_touched = False
    gofmt_files: set[str] = set()

    # Web tracking
    web_all_reasons: list[str] = []
    web_related_files: set[str] = set()
    web_test_files: set[str] = set()
    web_reasons: list[str] = []
    web_typecheck = False
    web_build = False

    # E2E tracking
    e2e_all_reasons: list[str] = []
    e2e_spec_reasons: dict[str, list[str]] = defaultdict(list)
    e2e_deleted_specs: set[str] = set()

    def add_pkg(pkg_dir: str, file_path: str, reason: str, *, deleted: bool = False, prod: bool = True) -> None:
        pkg_entries[pkg_dir].append({"path": file_path, "deleted": deleted, "prod": prod})
        add_reason(pkg_reasons[pkg_dir], reason)
        if prod:
            prod_changed_pkgs.add(pkg_dir)

    def add_e2e_spec(spec: str, reason: str) -> None:
        add_reason(e2e_spec_reasons[spec], reason)

    def mark_full_go(reason: str) -> None:
        add_reason(full_go_reasons, reason)
        add_reason(race_reasons, reason)

    def classify_path(path: str, *, deleted: bool) -> None:
        nonlocal full_repo, go_touched, web_typecheck, web_build
        exists = not deleted and (root / path).exists()

        if path == ".github/workflows/ci.yml":
            full_repo = True
            add_reason(docs_reasons, f"changed {path}")
            add_reason(infra_reasons, f"changed {path}")
            add_reason(first_run_reasons, f"changed {path}")
            mark_full_go(f"changed {path}")
            add_reason(web_all_reasons, f"changed {path}")
            add_reason(web_reasons, f"changed {path}")
            web_typecheck = True
            web_build = True
            add_reason(e2e_all_reasons, f"changed {path}")
            return

        if path in NOOP_METADATA_EXACT or path.startswith(".github/ISSUE_TEMPLATE/") or path == ".github/pull_request_template.md" or "/__pycache__/" in f"/{path}":
            return

        if path.endswith(".md") or path.startswith("docs/") or os.path.basename(path).startswith("LICENSE"):
            add_reason(docs_reasons, f"changed {path}")
            return

        if path == "tests/check-docs.py":
            add_reason(docs_reasons, f"changed {path}")
            return

        if path in INFRA_FILES:
            add_reason(infra_reasons, f"changed {path}")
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
            for d in ("internal/daemon", "internal/daemon/backend/pi", "internal/daemon/backend/pi/pirpc", "internal/daemon/backend/pi/runtime", "cmd/mogud"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, path, f"fake Pi fixture {path}", deleted=True, prod=False)
            if path == "tests/fake_rpc.py":
                add_reason(first_run_reasons, f"changed {path}")
                add_e2e_spec("e2e/smoke.spec.mjs", f"changed {path}")
            return

        if path == "tests/fake_codex_app_server.py":
            go_touched = True
            for d in ("internal/daemon", "internal/daemon/backend/codex", "internal/daemon/backend/codex/rpc", "cmd/mogud"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, path, f"fake Codex fixture {path}", deleted=True, prod=False)
            add_reason(first_run_reasons, f"changed {path}")
            add_e2e_spec("e2e/codex-live.spec.mjs", f"changed {path}")
            return

        if path == "tests/fake_agy_acp.py":
            go_touched = True
            for d in ("internal/daemon", "internal/daemon/backend/agy", "internal/daemon/backend/agy/store", "cmd/mogud"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, path, f"fake AGY fixture {path}", deleted=True, prod=False)
            add_reason(first_run_reasons, f"changed {path}")
            return

        if path == "internal/daemon/testdata/handoff_pi.py":
            go_touched = True
            for d in ("internal/daemon", "internal/daemon/backend/pi"):
                if is_buildable_go_dir(root, d):
                    add_pkg(d, path, f"handoff Pi fixture {path}", deleted=True, prod=False)
            add_reason(first_run_reasons, f"changed {path}")
            add_e2e_spec("e2e/codex-live.spec.mjs", f"changed {path}")
            add_e2e_spec("e2e/multi-backend.spec.mjs", f"changed {path}")
            return

        if path == "tests/fixtures/transcript.json":
            go_touched = True
            if is_buildable_go_dir(root, "internal/tui"):
                if (root / "internal/tui/viewport_test.go").is_file():
                    add_pkg("internal/tui", "internal/tui/viewport_test.go", f"transcript fixture {path}", prod=False)
                else:
                    add_pkg("internal/tui", path, f"transcript fixture {path}", deleted=True)
            web_test_files.add("tests/transcript-contract.test.ts")
            add_reason(web_reasons, f"changed {path}")
            add_e2e_spec("e2e/transcript.spec.mjs", f"changed {path}")
            return

        if path == "tests/multi-backend/trace/mixed.json":
            go_touched = True
            for d in ("internal/daemon", "internal/tui"):
                if is_buildable_go_dir(root, d):
                    trace_test = f"{d}/client_trace_test.go"
                    if (root / trace_test).is_file():
                        add_pkg(d, trace_test, f"trace fixture {path}", prod=False)
                    else:
                        add_pkg(d, path, f"trace fixture {path}", deleted=True)
            web_test_files.add("tests/client-trace.test.ts")
            add_reason(web_reasons, f"changed {path}")
            return

        if path.startswith("examples/plugins/") and path.endswith(".lua"):
            add_reason(docs_reasons, f"changed example plugin {path}")
            go_touched = True
            if is_buildable_go_dir(root, "internal/daemon/plugin"):
                add_pkg("internal/daemon/plugin", path, f"example plugin {path}", deleted=True, prod=False)
            # Daemon wire tests also load example plugins at runtime.
            daemon_dir = root / "internal/daemon"
            plugin_tests = sorted(daemon_dir.glob("plugin*_test.go"))
            tool_usage = daemon_dir / "tool_usage_example_test.go"
            if tool_usage.is_file():
                plugin_tests.append(tool_usage)
            if plugin_tests:
                for pt in plugin_tests:
                    add_pkg("internal/daemon", f"internal/daemon/{pt.name}", f"example plugin {path}", prod=False)
            elif is_buildable_go_dir(root, "internal/daemon"):
                add_pkg("internal/daemon", path, f"example plugin {path}", deleted=True)
            for spec in map_go_e2e(path):
                add_e2e_spec(spec, f"changed {path}")
            return

        if path in ("go.mod", "go.sum"):
            go_touched = True
            add_reason(first_run_reasons, f"changed {path}")
            mark_full_go(f"dependency manifest {path}")
            return

        if path.startswith("web/"):
            classify_web_path(path, deleted=deleted, exists=exists)
            return

        if path.startswith("tests/"):
            # Go packages under tests/ (e.g. tests/ptyshot, tests/internal/ptyscreen)
            rel_dir = os.path.dirname(path)
            if path.endswith(".go") and is_buildable_go_dir(root, rel_dir):
                go_touched = True
                if exists:
                    gofmt_files.add(path)
                add_pkg(rel_dir, path, f"changed {path}", deleted=deleted, prod=not is_go_test_file(path))
                return
            if path.startswith(("tests/multi-backend/", "tests/ptyshot/")):
                return
            go_touched = True
            mark_full_go(f"unclassified test harness file {path}")
            return

        # Cross-module hooks for specific Go paths before general package resolution.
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
            add_reason(web_reasons, f"backend factory {path}")

        if path in FIRST_RUN_EXACT:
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

        # Resolve nearest enclosing Go package.
        cur = path
        while "/" in cur:
            cur = cur.rsplit("/", 1)[0]
            if is_buildable_go_dir(root, cur):
                go_touched = True
                is_prod = not is_go_test_file(path)
                # Resource files in testdata/ only affect that package's tests, not reverse deps.
                if "/testdata/" in path or path.endswith("/testdata"):
                    is_prod = False
                add_pkg(cur, path, f"changed {path}", deleted=deleted, prod=is_prod)
                return
            # A deleted Go file whose package directory disappeared must trigger a full Go run.
            if path.endswith(".go") and deleted:
                break

        if path.endswith(".go"):
            go_touched = True
            mark_full_go(f"removed or root-level Go package ({path})")

    def classify_web_path(path: str, *, deleted: bool, exists: bool) -> None:
        nonlocal web_typecheck, web_build
        rel = path.removeprefix("web/")

        if path == "web/scripts/e2e-schedule.sh":
            add_reason(infra_reasons, f"changed {path}")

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

        # E2E mapping for non-test Web files.
        all_e2e, specs = map_web_e2e(path)
        if all_e2e:
            add_reason(e2e_all_reasons, f"changed {path}")
        else:
            for s in specs:
                add_e2e_spec(s, f"changed {path}")

        # Build / typecheck triggers.
        if path in ("web/package.json", "web/package-lock.json", "web/tsconfig.json", "web/vite.config.ts", "web/index.html"):
            web_typecheck = True
            web_build = True
            add_reason(web_all_reasons, f"Web config {path}")
            add_reason(web_reasons, f"Web config {path}")
            return

        if is_web_ts_or_vue(path):
            web_typecheck = True
            if not is_web_test_file(path):
                web_build = True
        elif path.startswith("web/src/styles/") or path.startswith("web/public/"):
            web_build = True

        # CSS / public assets are checked by dedicated static guard tests (not TS import graph).
        if path.startswith("web/src/styles/") and path.endswith(".css"):
            web_test_files.add("tests/themes.test.ts")
            web_test_files.add("tests/backend-boundary.test.ts")
            add_reason(web_reasons, f"Web style {path}")
            return
        if path.startswith("web/public/"):
            web_test_files.add("tests/backend-boundary.test.ts")
            add_reason(web_reasons, f"Web asset {path}")
            return

        if deleted or not exists:
            add_reason(web_all_reasons, f"deleted Web file {path}")
            add_reason(web_reasons, f"deleted Web file {path}")
            return

        if is_web_test_file(path):
            web_test_files.add(rel)
            add_reason(web_reasons, f"Web test {path}")
            if path.startswith("web/src/"):
                web_test_files.add("tests/themes.test.ts")
            return

        if path.startswith("web/tests/"):
            # Shared test helper like web/tests/helpers.ts -> vitest related tracks every consumer.
            web_related_files.add(rel)
            add_reason(web_reasons, f"Web test helper {path}")
            return

        if is_web_source_code(path):
            web_related_files.add(rel)
            web_test_files.update(("tests/security.test.ts", "tests/backend-boundary.test.ts", "tests/themes.test.ts"))
            add_reason(web_reasons, f"Web source {path}")
            return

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

    # If only an E2E spec was deleted and no other E2E spec was selected, run smoke as a sanity check.
    if e2e_deleted_specs and not e2e_all_reasons and not e2e_spec_reasons:
        add_e2e_spec("e2e/smoke.spec.mjs", f"deleted E2E spec(s) {', '.join(sorted(e2e_deleted_specs))}")

    # Filter out any E2E spec that does not exist on disk (e.g., deleted in this diff).
    for spec in list(e2e_spec_reasons.keys()):
        if not (root / "web" / spec).is_file():
            del e2e_spec_reasons[spec]

    # Build Go execution plan.
    go_focused: list[dict[str, Any]] = []
    go_packages: dict[str, list[str]] = defaultdict(list)
    go_full = bool(full_go_reasons)

    if not go_full and pkg_entries:
        for pkg_dir in sorted(pkg_entries.keys()):
            focused, why = focus_go_package(root, pkg_dir, pkg_entries[pkg_dir])
            if focused is not None:
                go_focused.append(focused)
            else:
                pkg = f"./{pkg_dir}"
                for r in pkg_reasons[pkg_dir]:
                    add_reason(go_packages[pkg], r)
                add_reason(go_packages[pkg], why)

        if not skip_go_list and prod_changed_pkgs:
            seed_list = sorted(f"./{d}" for d in prod_changed_pkgs)
            rev_reasons, rev_failed = expand_go_revdeps(root, seed_list)
            if rev_failed:
                mark_full_go("go list failed while expanding reverse dependencies")
                go_full = True
            else:
                focused_pkgs = {f["pkg"] for f in go_focused}
                for rpkg, rlist in sorted(rev_reasons.items()):
                    if rpkg in focused_pkgs:
                        continue
                    for r in rlist:
                        add_reason(go_packages[rpkg], r)

    # Always run internal/archtest (~0.3s) when Go files changed unless already running all packages.
    if go_touched and not go_full and is_buildable_go_dir(root, "internal/archtest"):
        if "./internal/archtest" not in {f["pkg"] for f in go_focused}:
            add_reason(go_packages["./internal/archtest"], "architecture & backend-boundary guard")

    if go_full:
        go_focused = []
        go_packages = defaultdict(list)

    go_run = go_full or bool(go_focused) or bool(go_packages)

    if race_opt == "1":
        go_mode = "test-race"
        race_reasons_out = ["forced by RACE=1"]
    elif race_opt == "0":
        go_mode = "test"
        race_reasons_out = ["disabled by RACE=0"]
    else:
        if race_reasons:
            go_mode = "test-race"
            race_reasons_out = list(race_reasons)
        else:
            go_mode = "test"
            race_reasons_out = []

    vet_pkgs = ["./..."] if go_full else sorted({f["pkg"] for f in go_focused} | set(go_packages.keys()))

    # Build Web execution plan.
    if web_all_reasons:
        web_mode = "all"
        web_run = True
        web_related_out: list[str] = []
        web_test_out: list[str] = []
    elif web_related_files:
        web_mode = "related"
        web_run = True
        web_related_out = sorted(web_related_files)
        web_test_out = sorted(web_test_files)
    elif web_test_files:
        web_mode = "files"
        web_run = True
        web_related_out = []
        web_test_out = sorted(web_test_files)
    else:
        web_mode = "none"
        web_run = web_typecheck or web_build
        web_related_out = []
        web_test_out = []

    # Build E2E execution plan.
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
            "focused": go_focused,
            "packages": [{"pkg": k, "reasons": go_packages[k]} for k in sorted(go_packages.keys())],
            "gofmt_files": sorted(gofmt_files),
            "vet_pkgs": vet_pkgs,
        },
        "web": {
            "run": web_run,
            "mode": web_mode,
            "related_files": web_related_out,
            "test_files": web_test_out,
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
        race_label = "race" if go["mode"] == "test-race" else "standard"
        race_note = "; ".join(go["race_reasons"]) if go["race_reasons"] else "no concurrency or session-lifecycle changes"
        lines.append(f"  - Go ({race_label} — {race_note}):")
        if go["full"]:
            lines.append(f"      ./... (all packages; {'; '.join(go['full_reasons'])})")
        else:
            for f in go["focused"]:
                lines.append(f"      {f['pkg']} [focused {f['test_count']} test(s) from {f['file_count']} file(s)] ({'; '.join(f['reasons'])})")
            for p in go["packages"]:
                lines.append(f"      {p['pkg']} ({'; '.join(p['reasons'])})")

    if plan["first_run"]["run"]:
        lines.append(f"  - First-run: bash tests/first-run.sh ({'; '.join(plan['first_run']['reasons'])})")

    web = plan["web"]
    if web["run"]:
        lines.append("  - Web:")
        if web["mode"] == "all":
            lines.append(f"      npm test (all unit tests; {'; '.join(web['reasons'])})")
        elif web["mode"] == "related":
            lines.append(f"      vitest related {' '.join(web['related_files'])}")
            if web["test_files"]:
                lines.append(f"      vitest run {' '.join(web['test_files'])} (guards/explicit tests)")
        elif web["mode"] == "files":
            lines.append(f"      vitest run {' '.join(web['test_files'])} ({'; '.join(web['reasons'])})")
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

    emit("plan_empty", plan["empty"])
    emit("run_docs", plan["docs"]["run"])
    emit("run_infra", plan["infra"]["run"])
    emit("run_first_run", plan["first_run"]["run"])
    emit("run_go", plan["go"]["run"])
    emit("go_full", plan["go"]["full"])
    emit("go_mode", plan["go"]["mode"])
    emit("go_focused_pkgs", [f["pkg"] for f in plan["go"]["focused"]])
    emit("go_focused_pats", [f["pattern"] for f in plan["go"]["focused"]])
    emit("go_whole_pkgs", [x["pkg"] for x in plan["go"]["packages"]])
    emit("go_gofmt_files", plan["go"]["gofmt_files"])
    emit("go_vet_pkgs", plan["go"]["vet_pkgs"])
    emit("run_web", plan["web"]["run"])
    emit("web_mode", plan["web"]["mode"])
    emit("web_related_files", plan["web"]["related_files"])
    emit("web_test_files", plan["web"]["test_files"])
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

    plan = build_plan(
        root,
        changes,
        label,
        missing_head=missing_head,
        race_opt=args.race,
        e2e_opt=args.e2e,
        skip_go_list=args.no_go_list,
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
