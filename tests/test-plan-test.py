#!/usr/bin/env python3
"""Regression tests for tests/test-plan.py (change-based test selection)."""

from __future__ import annotations

import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest


REPO_ROOT = Path(__file__).resolve().parents[1]
PLANNER_PATH = REPO_ROOT / "tests" / "test-plan.py"

spec = importlib.util.spec_from_file_location("test_plan", PLANNER_PATH)
assert spec and spec.loader
tp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tp)


def write_files(root: Path, files: dict[str, str]) -> None:
    for rel, content in files.items():
        p = root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(content, encoding="utf-8")


def init_git(root: Path) -> None:
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    subprocess.run(["git", "add", "."], cwd=root, check=True)
    subprocess.run(
        ["git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "init"],
        cwd=root,
        check=True,
    )


def make_fixture(root: Path) -> None:
    write_files(root, {
        "internal/daemon/server.go": "package daemon\ntype Server struct{}\n",
        "internal/daemon/feature.go": "package daemon\nfunc helperFeature() {}\n",
        "internal/daemon/feature_test.go": "package daemon\nimport \"testing\"\nfunc TestFeatureUnit(t *testing.T) {}\n",
        "internal/daemon/concurrent.go": "package daemon\nimport \"sync\"\ntype LockBox struct { mu sync.Mutex }\nfunc (b *LockBox) Touch() { b.mu.Lock(); b.mu.Unlock() }\n",
        "internal/archtest/deps_test.go": "package archtest\nimport \"testing\"\nfunc TestArch(t *testing.T) {}\n",
        "web/e2e/smoke.spec.mjs": "",
        "web/e2e/journey.spec.mjs": "",
        "web/e2e/dashboard.spec.mjs": "",
        "web/e2e/sidebar.spec.mjs": "",
        "web/e2e/archive.spec.mjs": "",
        "web/e2e/mobile-nav.spec.mjs": "",
        "web/e2e/themes.spec.mjs": "",
        "web/e2e/worktrees.spec.mjs": "",
        "web/e2e/context.spec.mjs": "",
        "web/e2e/worker.spec.mjs": "",
        "web/e2e/tools.spec.mjs": "",
        "web/e2e/plugin-actions.spec.mjs": "",
        "web/e2e/transcript.spec.mjs": "",
        "web/e2e/codex-live.spec.mjs": "",
        "web/e2e/multi-backend.spec.mjs": "",
        "web/e2e/file-preview.spec.mjs": "",
        "web/e2e/composer.spec.mjs": "",
        "web/e2e/mobile-composer.spec.mjs": "",
        "web/e2e/daemons.spec.mjs": "",
        "web/e2e/dialogs.spec.mjs": "",
        "web/e2e/shell.spec.mjs": "",
        "web/e2e/viewport.spec.mjs": "",
        "web/e2e/summary.spec.mjs": "",
        "web/e2e/secure.spec.mjs": "",
    })


class TestPlanUnit(unittest.TestCase):
    def test_docs_and_metadata_only(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            plan = tp.build_plan(root, [{"status": "M", "path": "docs/guide.md"}], "HEAD", skip_go_list=True)
            self.assertTrue(plan["docs"]["run"])
            self.assertFalse(plan["go"]["run"])
            self.assertFalse(plan["web"]["run"])
            self.assertFalse(plan["e2e"]["run"])
            self.assertFalse(plan["infra"]["run"])

            noop = tp.build_plan(root, [{"status": "M", "path": ".gitignore"}], "HEAD", skip_go_list=True)
            self.assertTrue(noop["empty"])

    def test_go_package_selection_and_race_detection(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            write_files(root, {
                "internal/daemon/execution/controller.go": "package execution\nfunc Step() {}\n",
                "internal/daemon/backend/stdiorpc/process.go": "package stdiorpc\nfunc Start() {}\n",
                "internal/filematch/match.go": "package filematch\nfunc Rank() {}\n",
                "internal/tui/sidebar.go": "package tui\nfunc Render() {}\n",
            })

            # Test-only edit -> runs that package + archtest (in --no-go-list fallback), no race, no E2E.
            test_only = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/feature_test.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(test_only["go"]["mode"], "test")
            self.assertFalse(test_only["e2e"]["run"])
            self.assertEqual([p["pkg"] for p in test_only["go"]["packages"]], ["./internal/archtest", "./internal/daemon"])

            # Session-lifecycle file -> auto race on daemon (archtest stays non-race!) + mapped E2E.
            hub = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/server.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(hub["go"]["mode"], "test-race")
            by_pkg = {p["pkg"]: p for p in hub["go"]["packages"]}
            self.assertTrue(by_pkg["./internal/daemon"]["race"])
            self.assertFalse(by_pkg["./internal/archtest"]["race"])
            self.assertEqual(hub["e2e"]["specs"], ["e2e/journey.spec.mjs", "e2e/smoke.spec.mjs"])

            # Concurrency primitives in file -> auto race.
            conc = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/concurrent.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(conc["go"]["mode"], "test-race")
            self.assertTrue(any("concurrency primitives" in r for r in conc["go"]["race_reasons"]))

            # Lifecycle packages -> auto race.
            for rel in ("internal/daemon/execution/controller.go", "internal/daemon/backend/stdiorpc/process.go"):
                plan = tp.build_plan(root, [{"status": "M", "path": rel}], "HEAD", skip_go_list=True)
                self.assertEqual(plan["go"]["mode"], "test-race", rel)

            # Pure non-concurrent packages -> standard mode + cacheable flag on allowlisted pure pkgs.
            fm = tp.build_plan(root, [{"status": "M", "path": "internal/filematch/match.go"}], "HEAD", skip_go_list=True)
            self.assertEqual(fm["go"]["mode"], "test")
            fm_pkg = {p["pkg"]: p for p in fm["go"]["packages"]}["./internal/filematch"]
            self.assertTrue(fm_pkg["cacheable"])

            tui = tp.build_plan(root, [{"status": "M", "path": "internal/tui/sidebar.go"}], "HEAD", skip_go_list=True)
            self.assertEqual(tui["go"]["mode"], "test")
            tui_pkg = {p["pkg"]: p for p in tui["go"]["packages"]}["./internal/tui"]
            self.assertFalse(tui_pkg["cacheable"])

            # Explicit overrides win.
            forced_on = tp.build_plan(
                root, [{"status": "M", "path": "internal/filematch/match.go"}], "HEAD", race_opt="1", skip_go_list=True
            )
            self.assertEqual(forced_on["go"]["mode"], "test-race")
            self.assertFalse({p["pkg"]: p for p in forced_on["go"]["packages"]}["./internal/filematch"]["cacheable"])
            forced_off = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/concurrent.go"}], "HEAD", race_opt="0", skip_go_list=True
            )
            self.assertEqual(forced_off["go"]["mode"], "test")

    def test_go_delete_and_rename_edge_cases(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            write_files(root, {"internal/newpkg/a.go": "package newpkg\nfunc A() {}\n"})

            del_in_pkg = tp.build_plan(
                root, [{"status": "D", "path": "internal/daemon/gone_test.go"}], "HEAD", skip_go_list=True
            )
            self.assertFalse(del_in_pkg["go"]["full"])
            self.assertIn("./internal/daemon", [p["pkg"] for p in del_in_pkg["go"]["packages"]])

            del_pkg = tp.build_plan(
                root, [{"status": "D", "path": "internal/removedpkg/only.go"}], "HEAD", skip_go_list=True
            )
            self.assertTrue(del_pkg["go"]["full"])
            self.assertEqual(del_pkg["go"]["mode"], "test-race")

            ren_keep = tp.build_plan(
                root,
                [{"status": "R", "old_path": "internal/daemon/old.go", "path": "internal/newpkg/a.go"}],
                "HEAD",
                skip_go_list=True,
            )
            self.assertFalse(ren_keep["go"]["full"])
            pkgs = [p["pkg"] for p in ren_keep["go"]["packages"]]
            self.assertIn("./internal/daemon", pkgs)
            self.assertIn("./internal/newpkg", pkgs)

            ren_empty = tp.build_plan(
                root,
                [{"status": "R", "old_path": "internal/oldpkg/a.go", "path": "internal/newpkg/a.go"}],
                "HEAD",
                skip_go_list=True,
            )
            self.assertTrue(ren_empty["go"]["full"])

    def test_web_related_css_scoping_delete_rename_and_fine_e2e(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            write_files(root, {
                "web/src/features/dashboard/calendar.ts": "export const x = 1\n",
                "web/src/features/dashboard/WorktreeWidget.vue": "<template><div style='color: var(--mg-fg)'/></template>\n",
                "web/src/features/dashboard/calendar.test.ts": "",
                "web/src/features/transcript/FilePreview.vue": "<template><div/></template>\n",
                "web/src/features/transcript/ThinkingBlock.vue": "<template><div/></template>\n",
                "web/src/features/settings/ThemeSwatch.vue": "<template><div/></template>\n",
                "web/src/features/composer/ContextDialog.vue": "<template><div/></template>\n",
                "web/src/features/sidebar/SidebarRowAction.vue": "<template><div/></template>\n",
                "web/src/shell/PaneResizer.vue": "<template><div/></template>\n",
                "web/tests/markdown.test.ts": "",
                "web/src/styles/theme.css": "",
                "web/e2e/renamed.spec.mjs": "",
            })

            # Plain TS without var(--mg-) skips themes.test.ts, scopes MOGU_BOUNDARY_FILES,
            # and maps dashboard/calendar.ts ONLY to dashboard.spec.mjs (not worktrees!).
            src = tp.build_plan(
                root, [{"status": "M", "path": "web/src/features/dashboard/calendar.ts"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(src["web"]["mode"], "related")
            self.assertEqual(src["web"]["related_files"], ["src/features/dashboard/calendar.ts"])
            self.assertEqual(src["web"]["test_files"], ["tests/backend-boundary.test.ts", "tests/security.test.ts"])
            self.assertEqual(src["web"]["boundary_files"], ["src/features/dashboard/calendar.ts"])
            self.assertTrue(src["web"]["typecheck"])
            self.assertEqual(src["e2e"]["specs"], ["e2e/dashboard.spec.mjs"])

            # Vue file using var(--mg-*) DOES run themes.test.ts, and WorktreeWidget maps to dashboard+worktrees.
            ww = tp.build_plan(
                root, [{"status": "M", "path": "web/src/features/dashboard/WorktreeWidget.vue"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(
                ww["web"]["test_files"],
                ["tests/backend-boundary.test.ts", "tests/security.test.ts", "tests/themes.test.ts"],
            )
            self.assertEqual(ww["e2e"]["specs"], ["e2e/dashboard.spec.mjs", "e2e/worktrees.spec.mjs"])

            # Fine-grained feature E2E mappings (including FilePreview gap fix and thoughts -> transcript).
            fp = tp.build_plan(root, [{"status": "M", "path": "web/src/features/transcript/FilePreview.vue"}], "HEAD", skip_go_list=True)
            self.assertEqual(fp["e2e"]["specs"], ["e2e/file-preview.spec.mjs"])

            th = tp.build_plan(root, [{"status": "M", "path": "web/src/features/transcript/ThinkingBlock.vue"}], "HEAD", skip_go_list=True)
            self.assertEqual(th["e2e"]["specs"], ["e2e/transcript.spec.mjs"])

            sw = tp.build_plan(root, [{"status": "M", "path": "web/src/features/settings/ThemeSwatch.vue"}], "HEAD", skip_go_list=True)
            self.assertEqual(sw["e2e"]["specs"], ["e2e/themes.spec.mjs"])

            cd = tp.build_plan(root, [{"status": "M", "path": "web/src/features/composer/ContextDialog.vue"}], "HEAD", skip_go_list=True)
            self.assertEqual(cd["e2e"]["specs"], ["e2e/context.spec.mjs"])

            sra = tp.build_plan(root, [{"status": "M", "path": "web/src/features/sidebar/SidebarRowAction.vue"}], "HEAD", skip_go_list=True)
            self.assertEqual(sra["e2e"]["specs"], ["e2e/mobile-nav.spec.mjs", "e2e/sidebar.spec.mjs"])

            pr = tp.build_plan(root, [{"status": "M", "path": "web/src/shell/PaneResizer.vue"}], "HEAD", skip_go_list=True)
            self.assertEqual(pr["e2e"]["specs"], ["e2e/shell.spec.mjs", "e2e/viewport.spec.mjs"])

            no_e2e = tp.build_plan(
                root,
                [{"status": "M", "path": "web/src/features/dashboard/calendar.ts"}],
                "HEAD",
                e2e_opt="0",
                skip_go_list=True,
            )
            self.assertFalse(no_e2e["e2e"]["run"])
            self.assertTrue(no_e2e["e2e"]["skipped_by_flag"])

            # Unit test under web/src/ does NOT needlessly trigger themes.test.ts!
            ut = tp.build_plan(
                root, [{"status": "M", "path": "web/src/features/dashboard/calendar.test.ts"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(ut["web"]["mode"], "files")
            self.assertEqual(ut["web"]["test_files"], ["src/features/dashboard/calendar.test.ts"])
            self.assertTrue(ut["web"]["typecheck"])
            self.assertFalse(ut["web"]["build"])
            self.assertFalse(ut["e2e"]["run"])

            css = tp.build_plan(
                root, [{"status": "M", "path": "web/src/styles/theme.css"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(css["web"]["mode"], "files")
            self.assertEqual(css["web"]["test_files"], ["tests/backend-boundary.test.ts", "tests/themes.test.ts"])
            self.assertEqual(css["web"]["boundary_files"], ["src/styles/theme.css"])
            self.assertFalse(css["web"]["typecheck"])
            self.assertEqual(css["e2e"]["specs"], ["e2e/themes.spec.mjs"])

            ren = tp.build_plan(
                root,
                [{
                    "status": "R",
                    "old_path": "web/src/features/sidebar/old.ts",
                    "path": "web/src/features/dashboard/calendar.ts",
                }],
                "HEAD",
                skip_go_list=True,
            )
            self.assertEqual(ren["web"]["mode"], "all")
            self.assertEqual(ren["web"]["boundary_files"], [])
            self.assertEqual(
                ren["e2e"]["specs"],
                ["e2e/dashboard.spec.mjs", "e2e/mobile-nav.spec.mjs", "e2e/sidebar.spec.mjs"],
            )

            del_e2e = tp.build_plan(
                root, [{"status": "D", "path": "web/e2e/deleted.spec.mjs"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(del_e2e["e2e"]["specs"], ["e2e/smoke.spec.mjs"])

            ren_e2e = tp.build_plan(
                root,
                [{"status": "R", "old_path": "web/e2e/old.spec.mjs", "path": "web/e2e/renamed.spec.mjs"}],
                "HEAD",
                skip_go_list=True,
            )
            self.assertEqual(ren_e2e["e2e"]["specs"], ["e2e/renamed.spec.mjs"])

            helpers = tp.build_plan(
                root, [{"status": "M", "path": "web/e2e/helpers.mjs"}], "HEAD", skip_go_list=True
            )
            self.assertTrue(helpers["e2e"]["all"])

    def test_web_dedicated_single_file_e2e_rules(self):
        cases = (
            ("web/src/stores/worktrees.ts", ("e2e/worktrees.spec.mjs",)),
            ("web/src/lib/pairing.ts", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/lib/daemonurl.ts", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/lib/fileLinks.ts", ("e2e/file-preview.spec.mjs", "e2e/transcript.spec.mjs")),
            ("web/src/stores/daemons.ts", ("e2e/daemons.spec.mjs",)),
            ("web/src/stores/daemon.ts", ("e2e/daemons.spec.mjs",)),
            ("web/src/stores/dashboard.ts", ("e2e/dashboard.spec.mjs",)),
            ("web/src/stores/pluginWidgets.ts", ("e2e/plugin-actions.spec.mjs", "e2e/summary.spec.mjs")),
            ("web/src/stores/routes.ts", ("e2e/multi-backend.spec.mjs", "e2e/composer.spec.mjs")),
            ("web/src/stores/modelPreviews.ts", ("e2e/multi-backend.spec.mjs", "e2e/composer.spec.mjs")),
            ("web/src/stores/prefs.ts", ("e2e/themes.spec.mjs", "e2e/transcript.spec.mjs", "e2e/shell.spec.mjs")),
            ("web/src/stores/active.ts", ("e2e/sidebar.spec.mjs", "e2e/daemons.spec.mjs")),
            ("web/src/protocol/auth.ts", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/protocol/secure.mjs", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/lib/markdown.ts", ("e2e/transcript.spec.mjs", "e2e/shell.spec.mjs")),
            ("web/src/lib/viewport.ts", ("e2e/viewport.spec.mjs", "e2e/transcript.spec.mjs", "e2e/mobile-composer.spec.mjs")),
            ("web/src/lib/images.ts", ("e2e/composer.spec.mjs", "e2e/transcript.spec.mjs")),
            ("web/src/lib/quota.ts", ("e2e/dashboard.spec.mjs", "e2e/sidebar.spec.mjs")),
            ("web/src/lib/recent.ts", ("e2e/sidebar.spec.mjs", "e2e/archive.spec.mjs")),
            ("web/src/lib/toolStatus.ts", ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
            ("web/src/ui/Markdown.vue", ("e2e/transcript.spec.mjs", "e2e/shell.spec.mjs")),
            ("web/src/ui/ToolFrame.vue", ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
            ("web/src/features/transcript/FilePreview.vue", ("e2e/file-preview.spec.mjs",)),
            ("web/src/features/transcript/filePreview.ts", ("e2e/file-preview.spec.mjs",)),
        )
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            write_files(root, {path: "export {}\n" for path, _ in cases})
            for path, want_specs in cases:
                with self.subTest(path=path):
                    plan = tp.build_plan(root, [{"status": "M", "path": path}], "HEAD", skip_go_list=True)
                    self.assertTrue(plan["e2e"]["run"])
                    self.assertFalse(plan["e2e"]["all"], f"{path} unexpectedly expanded to all E2E")
                    for spec in want_specs:
                        self.assertIn(spec, plan["e2e"]["specs"], f"{path} missed {spec}: got {plan['e2e']['specs']}")

    def test_cross_module_and_conservative_triggers(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            write_files(root, {
                "internal/proto/routes.go": "package proto\n",
                "internal/proto/pairing.go": "package proto\n",
                "internal/proto/apply.go": "package proto\n",
                "internal/daemon/backend/quartz.go": "package backend\n",
                "internal/daemon/backend/agy/store/store.go": "package store\n",
                "internal/daemon/backend/pi/titles.go": "package pi\n",
                "internal/daemon/plugin/host.go": "package plugin\n",
                "internal/tui/viewport_test.go": "package tui\nimport \"testing\"\nfunc TestViewport(t *testing.T) {}\n",
                "examples/plugins/context.lua": "",
                "tests/fixtures/transcript.json": "{}",
                "tests/fake_agy_acp.py": "",
                "web/e2e/secure.spec.mjs": "",
                "web/src/protocol/types.generated.ts": "export const PROTOCOL_VERSION = 10\n",
            })

            proto = tp.build_plan(root, [{"status": "M", "path": "internal/proto/routes.go"}], "HEAD", skip_go_list=True)
            self.assertTrue(proto["docs"]["run"])
            self.assertIn("tests/contract.test.ts", proto["web"]["test_files"])

            gen = tp.build_plan(root, [{"status": "M", "path": "web/src/protocol/types.generated.ts"}], "HEAD", skip_go_list=True)
            self.assertIn("./internal/proto", [p["pkg"] for p in gen["go"]["packages"]])

            pairing = tp.build_plan(root, [{"status": "M", "path": "internal/proto/pairing.go"}], "HEAD", skip_go_list=True)
            self.assertIn("tests/pairing.test.ts", pairing["web"]["test_files"])
            self.assertIn("tests/secure.test.ts", pairing["web"]["test_files"])
            self.assertEqual(pairing["e2e"]["specs"], ["e2e/secure.spec.mjs"])

            apply_plan = tp.build_plan(root, [{"status": "M", "path": "internal/proto/apply.go"}], "HEAD", skip_go_list=True)
            self.assertIn("tests/apply.test.ts", apply_plan["web"]["test_files"])

            # AGY prod edit -> race + first-run, NO unrelated Pi smoke.spec.mjs!
            agy_store = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/backend/agy/store/store.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(agy_store["go"]["mode"], "test-race")
            self.assertTrue(agy_store["first_run"]["run"])
            self.assertFalse(agy_store["e2e"]["run"])

            # Pi prod edit -> smoke.spec.mjs.
            pi_edit = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/backend/pi/titles.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(pi_edit["e2e"]["specs"], ["e2e/smoke.spec.mjs"])

            fake_agy = tp.build_plan(root, [{"status": "M", "path": "tests/fake_agy_acp.py"}], "HEAD", skip_go_list=True)
            self.assertFalse(fake_agy["go"]["full"])
            self.assertTrue(fake_agy["first_run"]["run"])
            self.assertIn("./internal/daemon/backend/agy/store", [p["pkg"] for p in fake_agy["go"]["packages"]])

            # Backend factory file edit -> full backend-boundary scan (boundary_files empty!).
            backend = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/backend/quartz.go"}], "HEAD", skip_go_list=True
            )
            self.assertIn("tests/backend-boundary.test.ts", backend["web"]["test_files"])
            self.assertEqual(backend["web"]["boundary_files"], [])

            lua = tp.build_plan(root, [{"status": "M", "path": "examples/plugins/context.lua"}], "HEAD", skip_go_list=True)
            self.assertTrue(lua["docs"]["run"])
            self.assertEqual(lua["e2e"]["specs"], ["e2e/context.spec.mjs"])
            self.assertIn("./internal/daemon", [p["pkg"] for p in lua["go"]["packages"]])

            tr = tp.build_plan(root, [{"status": "M", "path": "tests/fixtures/transcript.json"}], "HEAD", skip_go_list=True)
            self.assertEqual(tr["web"]["test_files"], ["tests/transcript-contract.test.ts"])
            self.assertEqual(tr["e2e"]["specs"], ["e2e/transcript.spec.mjs"])
            self.assertIn("./internal/tui", [p["pkg"] for p in tr["go"]["packages"]])

            sandbox = tp.build_plan(root, [{"status": "M", "path": "tests/e2e-env.sh"}], "HEAD", skip_go_list=True)
            self.assertTrue(sandbox["infra"]["run"])
            self.assertTrue(sandbox["go"]["full"])
            self.assertTrue(sandbox["e2e"]["all"])

            ci = tp.build_plan(root, [{"status": "M", "path": ".github/workflows/ci.yml"}], "HEAD", skip_go_list=True)
            self.assertTrue(ci["full_repo"])
            self.assertTrue(ci["docs"]["run"])
            self.assertTrue(ci["infra"]["run"])
            self.assertTrue(ci["go"]["full"])
            self.assertEqual(ci["web"]["mode"], "all")
            self.assertTrue(ci["e2e"]["all"])

            unknown_test = tp.build_plan(root, [{"status": "A", "path": "tests/mystery.sh"}], "HEAD", skip_go_list=True)
            self.assertTrue(unknown_test["go"]["full"])

    def test_real_git_goimpact_revdeps_focus_and_range(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            write_files(root, {
                "go.mod": "module example.invalid/rev\n\ngo 1.26\n",
                "a/a.go": "package a\nfunc A() int { return 1 }\nfunc Unused() int { return 2 }\n",
                "a/a_test.go": "package a\nimport \"testing\"\nfunc TestA1(t *testing.T) { _ = A() }\nfunc TestA2(t *testing.T) { _ = Unused() }\nfunc TestA3(t *testing.T) {}\n",
                "b/b.go": "package b\nimport \"example.invalid/rev/a\"\nfunc B() int { return a.A() }\n",
                "b/b_test.go": "package b\nimport \"testing\"\nfunc TestB(t *testing.T) { _ = B() }\n",
                "c/c.go": "package c\nimport \"example.invalid/rev/a\"\nfunc C() int { return a.Unused() }\n",
                "c/c_test.go": "package c\nimport \"testing\"\nfunc TestC(t *testing.T) { _ = C() }\n",
                "tdep/tdep.go": "package tdep\nfunc T() int { return 1 }\n",
                "tdep/tdep_test.go": "package tdep_test\nimport (\n\t\"testing\"\n\t\"example.invalid/rev/a\"\n)\nfunc TestTdep(t *testing.T) { _ = a.A() }\n",
                "aftert/aftert.go": "package aftert\nimport \"example.invalid/rev/tdep\"\nfunc F() int { return tdep.T() }\n",
                "aftert/aftert_test.go": "package aftert\nimport \"testing\"\nfunc TestAfter(t *testing.T) { _ = F() }\n",
            })
            init_git(root)

            # Edit a.A -> selects ./a, ./b, and 1-hop test revdep ./tdep;
            # prunes ./c (only uses a.Unused) and ./aftert (must NOT traverse out of TestImports!).
            (root / "a/a.go").write_text("package a\nfunc A() int { return 10 }\nfunc Unused() int { return 2 }\n", encoding="utf-8")
            label, changes, missing = tp.collect_git_changes(root, None, None)
            self.assertFalse(missing)
            plan = tp.build_plan(root, changes, label, diff_base="HEAD")
            self.assertTrue(plan["go"]["goimpact"])
            pkgs = [p["pkg"] for p in plan["go"]["packages"]]
            self.assertEqual(pkgs, ["./a", "./b", "./tdep"])
            self.assertIn("reverse dependency of ./a", tp.format_text(plan))

            # Single test edit -> focuses ONLY ^TestA3$, NO revdeps!
            subprocess.run(["git", "checkout", "--", "a/a.go"], cwd=root, check=True)
            (root / "a/a_test.go").write_text(
                "package a\nimport \"testing\"\nfunc TestA1(t *testing.T) { _ = A() }\nfunc TestA2(t *testing.T) { _ = Unused() }\nfunc TestA3(t *testing.T) { t.Log(\"ok\") }\n",
                encoding="utf-8",
            )
            label, changes, _ = tp.collect_git_changes(root, None, None)
            test_only = tp.build_plan(root, changes, label, diff_base="HEAD")
            self.assertEqual(len(test_only["go"]["packages"]), 1)
            self.assertEqual(test_only["go"]["packages"][0]["pkg"], "./a")
            self.assertEqual(test_only["go"]["packages"][0]["mode"], "focused")
            self.assertEqual(test_only["go"]["packages"][0]["run_pattern"], "^TestA3$")

            subprocess.run(["git", "checkout", "-qb", "feat"], cwd=root, check=True)
            subprocess.run(["git", "add", "a/a_test.go"], cwd=root, check=True)
            subprocess.run(
                ["git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "feat"],
                cwd=root,
                check=True,
            )
            base_sha = subprocess.check_output(["git", "rev-parse", "HEAD~1"], cwd=root, text=True).strip()
            rlabel, rchanges, _ = tp.collect_git_changes(root, None, f"{base_sha}...HEAD")
            rplan = tp.build_plan(root, rchanges, rlabel, git_range=f"{base_sha}...HEAD")
            self.assertEqual([p["pkg"] for p in rplan["go"]["packages"]], ["./a"])
            self.assertEqual(rplan["go"]["packages"][0]["run_pattern"], "^TestA3$")
            gh_out = tp.format_github_output(rplan)
            self.assertIn("go=true", gh_out)
            self.assertIn("e2e=false", gh_out)

    def test_all_repo_e2e_specs_are_mapped(self):
        """Guard against newly added web/e2e/*.spec.mjs files being omitted from feature mappings."""
        # thoughts.spec.mjs is folded into transcript.spec.mjs in web-overhaul.
        all_specs = {f"e2e/{p.name}" for p in (REPO_ROOT / "web/e2e").glob("*.spec.mjs")} - {"e2e/thoughts.spec.mjs"}
        probes = [
            "web/src/features/sidebar/Sidebar.vue",
            "web/src/features/sidebar/WorktreePicker.vue",
            "web/src/features/composer/Composer.vue",
            "web/src/features/composer/ContextDialog.vue",
            "web/src/features/composer/RoutePanel.vue",
            "web/src/features/transcript/TranscriptView.vue",
            "web/src/features/transcript/FilePreview.vue",
            "web/src/features/daemons/DaemonPanel.vue",
            "web/src/features/dashboard/EmptyMain.vue",
            "web/src/features/dialogs/InlineDialogs.vue",
            "web/src/features/plugins/SessionSummary.vue",
            "web/src/features/tools/ToolShell.vue",
            "web/src/features/inspector/InspectorFrame.vue",
            "web/src/features/settings/AppearanceSection.vue",
            "web/src/features/fork/ForkPicker.vue",
            "web/src/shell/AppShell.vue",
            "web/src/protocol/client.ts",
            "internal/daemon/backend/codex/driver.go",
        ]
        covered: set[str] = set()
        for probe in probes:
            if probe.startswith("web/"):
                _, specs = tp.map_web_e2e(probe)
                covered.update(specs)
            else:
                covered.update(tp.map_go_e2e(probe))
        self.assertEqual(all_specs - covered, set(), f"unmapped E2E specs: {sorted(all_specs - covered)}")

    def test_shell_and_summary_file_formats(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            init_git(root)
            (root / "internal/daemon/feature.go").write_text("package daemon\nfunc helperFeature() { _ = 1 }\n", encoding="utf-8")

            proc = subprocess.run(
                ["python3", "-B", "-I", str(PLANNER_PATH), "--root", str(root), "--no-go-list", "--format", "shell"],
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertIn("Selected checks:", proc.stderr)
            eval_proc = subprocess.run(
                ["bash", "-euo", "pipefail", "-c", proc.stdout + '\nprintf "%s|%s\\n" "$run_go" "${go_std_whole_pkgs[*]}"'],
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertEqual(eval_proc.stdout.strip(), "true|./internal/archtest ./internal/daemon")

            summary = root / "summary.txt"
            gh = subprocess.run(
                [
                    "python3", "-B", "-I", str(PLANNER_PATH),
                    "--root", str(root), "--no-go-list",
                    "--format", "github-output", "--summary-file", str(summary),
                ],
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertIn("go=true", gh.stdout)
            self.assertIn("Selected checks:", gh.stderr)
            self.assertIn("Selected checks:", summary.read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
