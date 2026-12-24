#!/usr/bin/env python3
"""Regression tests for tests/test-plan.py (smart change-based test selection)."""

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


def make_large_pkg_fixture(root: Path, pkg: str = "internal/daemon", extra_tests: int = 16) -> None:
    files = {
        f"{pkg}/server.go": "package daemon\ntype Server struct{}\nfunc (s *Server) Serve() {}\n",
        f"{pkg}/handle.go": "package daemon\nfunc (s *Server) dispatch() { s.Serve(); s.handleFeature() }\n",
        f"{pkg}/feature.go": (
            'package daemon\nimport "example/proto"\n'
            "func (s *Server) handleFeature() { _ = proto.MethodFeatureList; helperFeature() }\n"
            "func helperFeature() {}\n"
        ),
        f"{pkg}/feature_test.go": "package daemon\nimport \"testing\"\nfunc TestFeatureUnit(t *testing.T) { helperFeature() }\n",
        f"{pkg}/feature_wire_test.go": (
            'package daemon\nimport ("testing"; "example/proto")\n'
            "func TestFeatureWire(t *testing.T) { _ = proto.MethodFeatureList }\n"
        ),
        f"{pkg}/helper_test.go": "package daemon\nfunc sharedFixtureHelper() int { return 1 }\n",
        f"{pkg}/consumer_a_test.go": "package daemon\nimport \"testing\"\nfunc TestConsumerA(t *testing.T) { _ = sharedFixtureHelper() }\n",
        f"{pkg}/consumer_b_test.go": "package daemon\nimport \"testing\"\nfunc TestConsumerB(t *testing.T) { _ = sharedFixtureHelper() }\n",
        f"{pkg}/init_test.go": "package daemon\nimport \"testing\"\nfunc TestMain(m *testing.M) {}\nfunc TestInitCase(t *testing.T) {}\n",
        f"{pkg}/concurrent.go": "package daemon\nimport \"sync\"\ntype LockBox struct { mu sync.Mutex }\nfunc (b *LockBox) Touch() { b.mu.Lock(); b.mu.Unlock() }\n",
        f"{pkg}/concurrent_test.go": "package daemon\nimport \"testing\"\nfunc TestConcurrentBox(t *testing.T) { var b LockBox; b.Touch() }\n",
        "internal/archtest/deps_test.go": "package archtest\nimport \"testing\"\nfunc TestArch(t *testing.T) {}\n",
        "web/e2e/smoke.spec.mjs": "",
        "web/e2e/journey.spec.mjs": "",
        "web/e2e/dashboard.spec.mjs": "",
        "web/e2e/sidebar.spec.mjs": "",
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
    }
    for i in range(extra_tests):
        files[f"{pkg}/other_{i:02d}.go"] = f"package daemon\nfunc otherProd{i:02d}(s *Server) {{ s.Serve() }}\n"
        files[f"{pkg}/other_{i:02d}_test.go"] = f"package daemon\nimport \"testing\"\nfunc TestOther{i:02d}(t *testing.T) {{}}\n"
    write_files(root, files)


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

    def test_go_test_only_focuses_and_traces_helpers(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_large_pkg_fixture(root)

            # Single test file without shared helpers -> only its tests, no race, no E2E.
            plan = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/feature_test.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(plan["go"]["mode"], "test")
            self.assertFalse(plan["e2e"]["run"])
            self.assertEqual(len(plan["go"]["focused"]), 1)
            self.assertEqual(plan["go"]["focused"][0]["pattern"], "^(TestFeatureUnit)$")
            self.assertEqual([p["pkg"] for p in plan["go"]["packages"]], ["./internal/archtest"])

            # Shared test helper file -> finds both consumer test files.
            helper_plan = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/helper_test.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(len(helper_plan["go"]["focused"]), 1)
            self.assertEqual(helper_plan["go"]["focused"][0]["pattern"], "^(TestConsumerA|TestConsumerB)$")

            # TestMain file -> conservatively falls back to whole package.
            init_plan = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/init_test.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(init_plan["go"]["focused"], [])
            self.assertIn("./internal/daemon", [p["pkg"] for p in init_plan["go"]["packages"]])

    def test_go_prod_focus_vs_core_hub_fallback(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_large_pkg_fixture(root)

            # Localized leaf prod file -> focuses on both direct and proto-matched tests.
            leaf = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/feature.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(leaf["go"]["mode"], "test")
            self.assertEqual(len(leaf["go"]["focused"]), 1)
            self.assertEqual(leaf["go"]["focused"][0]["pattern"], "^(TestFeatureUnit|TestFeatureWire)$")

            # Core hub file (referenced by 16+ prod files) -> conservatively runs whole package + race.
            hub = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/server.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(hub["go"]["focused"], [])
            self.assertEqual(hub["go"]["mode"], "test-race")
            self.assertIn("./internal/daemon", [p["pkg"] for p in hub["go"]["packages"]])
            self.assertEqual(hub["e2e"]["specs"], ["e2e/journey.spec.mjs", "e2e/smoke.spec.mjs"])

    def test_go_auto_race_detection_and_overrides(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_large_pkg_fixture(root)
            write_files(root, {
                "internal/daemon/execution/controller.go": "package execution\nfunc Step() {}\n",
                "internal/filematch/match.go": "package filematch\nfunc Rank() {}\n",
                "internal/tui/sidebar.go": "package tui\nfunc Render() {}\n",
            })

            # Concurrency primitives in file -> auto race.
            conc = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/concurrent.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(conc["go"]["mode"], "test-race")
            self.assertTrue(any("concurrency primitives" in r for r in conc["go"]["race_reasons"]))
            self.assertEqual(conc["go"]["focused"][0]["pattern"], "^(TestConcurrentBox)$")

            # Lifecycle package -> auto race.
            exec_plan = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/execution/controller.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(exec_plan["go"]["mode"], "test-race")

            # Pure non-concurrent packages -> standard mode.
            for rel in ("internal/filematch/match.go", "internal/tui/sidebar.go"):
                pure = tp.build_plan(root, [{"status": "M", "path": rel}], "HEAD", skip_go_list=True)
                self.assertEqual(pure["go"]["mode"], "test", rel)

            # Explicit overrides win.
            forced_on = tp.build_plan(
                root, [{"status": "M", "path": "internal/filematch/match.go"}], "HEAD", race_opt="1", skip_go_list=True
            )
            self.assertEqual(forced_on["go"]["mode"], "test-race")
            forced_off = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/concurrent.go"}], "HEAD", race_opt="0", skip_go_list=True
            )
            self.assertEqual(forced_off["go"]["mode"], "test")

    def test_go_delete_and_rename_edge_cases(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_large_pkg_fixture(root)
            write_files(root, {"internal/newpkg/a.go": "package newpkg\nfunc A() {}\n"})

            # Deleting one file inside an existing package -> runs whole package (not focused).
            del_in_pkg = tp.build_plan(
                root, [{"status": "D", "path": "internal/daemon/gone_test.go"}], "HEAD", skip_go_list=True
            )
            self.assertFalse(del_in_pkg["go"]["full"])
            self.assertEqual(del_in_pkg["go"]["focused"], [])
            self.assertIn("./internal/daemon", [p["pkg"] for p in del_in_pkg["go"]["packages"]])

            # Deleting the last Go file in a directory (package removed) -> conservative full Go + race.
            del_pkg = tp.build_plan(
                root, [{"status": "D", "path": "internal/removedpkg/only.go"}], "HEAD", skip_go_list=True
            )
            self.assertTrue(del_pkg["go"]["full"])
            self.assertEqual(del_pkg["go"]["mode"], "test-race")

            # Renaming across packages when old package still exists -> covers both packages.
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

            # Renaming out of an emptied package -> conservative full Go.
            ren_empty = tp.build_plan(
                root,
                [{"status": "R", "old_path": "internal/oldpkg/a.go", "path": "internal/newpkg/a.go"}],
                "HEAD",
                skip_go_list=True,
            )
            self.assertTrue(ren_empty["go"]["full"])

    def test_web_related_css_delete_rename_and_e2e(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_large_pkg_fixture(root)
            write_files(root, {
                "web/src/features/dashboard/calendar.ts": "export const x = 1\n",
                "web/src/features/dashboard/calendar.test.ts": "",
                "web/tests/markdown.test.ts": "",
                "web/src/styles/theme.css": "",
                "web/e2e/renamed.spec.mjs": "",
            })

            # Source edit -> vitest related + static guards + typecheck + mapped E2E.
            src = tp.build_plan(
                root, [{"status": "M", "path": "web/src/features/dashboard/calendar.ts"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(src["web"]["mode"], "related")
            self.assertEqual(src["web"]["related_files"], ["src/features/dashboard/calendar.ts"])
            self.assertEqual(
                src["web"]["test_files"],
                ["tests/backend-boundary.test.ts", "tests/security.test.ts", "tests/themes.test.ts"],
            )
            self.assertTrue(src["web"]["typecheck"])
            self.assertEqual(src["e2e"]["specs"], ["e2e/dashboard.spec.mjs"])

            # E2E=0 skips E2E cleanly while recording affected specs.
            no_e2e = tp.build_plan(
                root,
                [{"status": "M", "path": "web/src/features/dashboard/calendar.ts"}],
                "HEAD",
                e2e_opt="0",
                skip_go_list=True,
            )
            self.assertFalse(no_e2e["e2e"]["run"])
            self.assertTrue(no_e2e["e2e"]["skipped_by_flag"])
            self.assertEqual(no_e2e["e2e"]["specs"], ["e2e/dashboard.spec.mjs"])

            # Unit test only -> runs typecheck (tsconfig covers tests), no E2E.
            ut = tp.build_plan(
                root, [{"status": "M", "path": "web/src/features/dashboard/calendar.test.ts"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(ut["web"]["mode"], "files")
            self.assertEqual(ut["web"]["test_files"], ["src/features/dashboard/calendar.test.ts", "tests/themes.test.ts"])
            self.assertTrue(ut["web"]["typecheck"])
            self.assertFalse(ut["web"]["build"])
            self.assertFalse(ut["e2e"]["run"])

            # CSS only -> dedicated guards, no typecheck, themes E2E.
            css = tp.build_plan(
                root, [{"status": "M", "path": "web/src/styles/theme.css"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(css["web"]["mode"], "files")
            self.assertEqual(css["web"]["test_files"], ["tests/backend-boundary.test.ts", "tests/themes.test.ts"])
            self.assertFalse(css["web"]["typecheck"])
            self.assertEqual(css["e2e"]["specs"], ["e2e/themes.spec.mjs"])

            # Renamed Web feature file -> full Web unit tests + E2E for BOTH old and new feature.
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
            self.assertEqual(
                ren["e2e"]["specs"],
                ["e2e/dashboard.spec.mjs", "e2e/mobile-nav.spec.mjs", "e2e/sidebar.spec.mjs"],
            )

            # Deleted E2E spec -> never attempts to run nonexistent file, runs smoke sanity check.
            del_e2e = tp.build_plan(
                root, [{"status": "D", "path": "web/e2e/deleted.spec.mjs"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(del_e2e["e2e"]["specs"], ["e2e/smoke.spec.mjs"])

            # Renamed E2E spec -> runs only the new existing spec.
            ren_e2e = tp.build_plan(
                root,
                [{"status": "R", "old_path": "web/e2e/old.spec.mjs", "path": "web/e2e/renamed.spec.mjs"}],
                "HEAD",
                skip_go_list=True,
            )
            self.assertEqual(ren_e2e["e2e"]["specs"], ["e2e/renamed.spec.mjs"])

            # Shared E2E helper -> conservative full E2E.
            helpers = tp.build_plan(
                root, [{"status": "M", "path": "web/e2e/helpers.mjs"}], "HEAD", skip_go_list=True
            )
            self.assertTrue(helpers["e2e"]["all"])

    def test_cross_module_and_conservative_triggers(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_large_pkg_fixture(root)
            write_files(root, {
                "internal/proto/routes.go": "package proto\n",
                "internal/proto/pairing.go": "package proto\n",
                "internal/proto/apply.go": "package proto\n",
                "internal/daemon/backend/quartz.go": "package backend\n",
                "internal/daemon/backend/agy/store/store.go": "package store\n",
                "internal/daemon/plugin/host.go": "package plugin\n",
                "internal/daemon/plugin_wire_test.go": "package daemon\nimport \"testing\"\nfunc TestPlug(t *testing.T) {}\n",
                "internal/tui/viewport_test.go": "package tui\nimport \"testing\"\nfunc TestViewport(t *testing.T) {}\n",
                "examples/plugins/context.lua": "",
                "tests/fixtures/transcript.json": "{}",
                "tests/fake_agy_acp.py": "",
                "web/e2e/secure.spec.mjs": "",
            })

            proto = tp.build_plan(root, [{"status": "M", "path": "internal/proto/routes.go"}], "HEAD", skip_go_list=True)
            self.assertTrue(proto["docs"]["run"])
            self.assertIn("tests/contract.test.ts", proto["web"]["test_files"])

            pairing = tp.build_plan(root, [{"status": "M", "path": "internal/proto/pairing.go"}], "HEAD", skip_go_list=True)
            self.assertIn("tests/pairing.test.ts", pairing["web"]["test_files"])
            self.assertIn("tests/secure.test.ts", pairing["web"]["test_files"])
            self.assertEqual(pairing["e2e"]["specs"], ["e2e/secure.spec.mjs"])

            apply_plan = tp.build_plan(root, [{"status": "M", "path": "internal/proto/apply.go"}], "HEAD", skip_go_list=True)
            self.assertIn("tests/apply.test.ts", apply_plan["web"]["test_files"])

            agy_store = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/backend/agy/store/store.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(agy_store["go"]["mode"], "test-race")

            fake_agy = tp.build_plan(root, [{"status": "M", "path": "tests/fake_agy_acp.py"}], "HEAD", skip_go_list=True)
            self.assertFalse(fake_agy["go"]["full"])
            self.assertTrue(fake_agy["first_run"]["run"])
            self.assertIn("./internal/daemon/backend/agy/store", [p["pkg"] for p in fake_agy["go"]["packages"]])

            backend = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/backend/quartz.go"}], "HEAD", skip_go_list=True
            )
            self.assertIn("tests/backend-boundary.test.ts", backend["web"]["test_files"])

            lua = tp.build_plan(root, [{"status": "M", "path": "examples/plugins/context.lua"}], "HEAD", skip_go_list=True)
            self.assertTrue(lua["docs"]["run"])
            self.assertEqual(lua["e2e"]["specs"], ["e2e/context.spec.mjs"])
            self.assertEqual(lua["go"]["focused"][0]["pattern"], "^(TestPlug)$")

            tr = tp.build_plan(root, [{"status": "M", "path": "tests/fixtures/transcript.json"}], "HEAD", skip_go_list=True)
            self.assertEqual(tr["web"]["test_files"], ["tests/transcript-contract.test.ts"])
            self.assertEqual(tr["e2e"]["specs"], ["e2e/transcript.spec.mjs"])
            self.assertEqual(tr["go"]["focused"][0]["pattern"], "^(TestViewport)$")

            # Core sandbox / CI workflow / unclassified tests file -> conservative expansion.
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

    def test_real_git_revdeps_rename_and_range(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            write_files(root, {
                "go.mod": "module example.invalid/rev\n\ngo 1.26\n",
                "a/a.go": "package a\nfunc A() int { return 1 }\n",
                "a/a_test.go": "package a\nimport \"testing\"\nfunc TestA(t *testing.T) { _ = A() }\n",
                "b/b.go": "package b\nimport \"example.invalid/rev/a\"\nfunc B() int { return a.A() }\n",
                "b/b_test.go": "package b\nimport \"testing\"\nfunc TestB(t *testing.T) { _ = B() }\n",
                "c/c.go": "package c\nfunc C() int { return 2 }\n",
                "c/c_test.go": "package c\nimport \"testing\"\nfunc TestC(t *testing.T) { _ = C() }\n",
            })
            init_git(root)

            # Prod change in a/ -> expands reverse dependent b/, excludes unrelated c/.
            (root / "a/a.go").write_text("package a\nfunc A() int { return 2 }\n", encoding="utf-8")
            label, changes, missing = tp.collect_git_changes(root, None, None)
            self.assertFalse(missing)
            plan = tp.build_plan(root, changes, label)
            pkgs = [p["pkg"] for p in plan["go"]["packages"]]
            self.assertEqual(pkgs, ["./a", "./b"])
            text = tp.format_text(plan)
            self.assertIn("reverse dependency of ./a", text)

            # Revert a/a.go, edit only a/a_test.go -> NO reverse dependent b/.
            subprocess.run(["git", "checkout", "--", "a/a.go"], cwd=root, check=True)
            (root / "a/a_test.go").write_text(
                "package a\nimport \"testing\"\nfunc TestA(t *testing.T) { if A() != 1 { t.Fatal() } }\n",
                encoding="utf-8",
            )
            label, changes, _ = tp.collect_git_changes(root, None, None)
            test_only = tp.build_plan(root, changes, label)
            self.assertEqual([f["pkg"] for f in test_only["go"]["focused"]], ["./a"])
            self.assertEqual(test_only["go"]["packages"], [])

            # Commit on a feature branch and query with --range (simulating CI PR).
            subprocess.run(["git", "checkout", "-qb", "feat"], cwd=root, check=True)
            subprocess.run(["git", "add", "a/a_test.go"], cwd=root, check=True)
            subprocess.run(
                ["git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "feat"],
                cwd=root,
                check=True,
            )
            base_sha = subprocess.check_output(["git", "rev-parse", "HEAD~1"], cwd=root, text=True).strip()
            rlabel, rchanges, _ = tp.collect_git_changes(root, None, f"{base_sha}...HEAD")
            rplan = tp.build_plan(root, rchanges, rlabel)
            self.assertEqual(rplan["go"]["focused"][0]["pkg"], "./a")
            gh_out = tp.format_github_output(rplan)
            self.assertIn("go=true", gh_out)
            self.assertIn("e2e=false", gh_out)

    def test_all_repo_e2e_specs_are_mapped(self):
        """Guard against newly added web/e2e/*.spec.mjs files being omitted from feature mappings."""
        all_specs = {f"e2e/{p.name}" for p in (REPO_ROOT / "web/e2e").glob("*.spec.mjs")}
        probes = [
            "web/src/features/sidebar/ResumeDialog.vue",
            "web/src/features/sidebar/WorktreePicker.vue",
            "web/src/features/composer/ContextDialog.vue",
            "web/src/features/composer/RoutePanel.vue",
            "web/src/features/composer/Composer.vue",
            "web/src/features/transcript/Transcript.vue",
            "web/src/features/daemons/DaemonPanel.vue",
            "web/src/features/dashboard/EmptyMain.vue",
            "web/src/features/dialogs/InlineDialogs.vue",
            "web/src/features/plugins/SessionSummary.vue",
            "web/src/features/plugins/ToolViewPage.vue",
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
            make_large_pkg_fixture(root)
            init_git(root)
            (root / "internal/daemon/feature.go").write_text(
                'package daemon\nimport "example/proto"\n'
                "func (s *Server) handleFeature() { _ = proto.MethodFeatureList; helperFeature() }\n"
                "func helperFeature() { _ = 1 }\n",
                encoding="utf-8",
            )

            # --format shell emits human summary on stderr and valid bash assignments on stdout.
            proc = subprocess.run(
                ["python3", "-B", "-I", str(PLANNER_PATH), "--root", str(root), "--no-go-list", "--format", "shell"],
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertIn("Selected checks:", proc.stderr)
            self.assertIn("go_focused_pats=('^(TestFeatureUnit|TestFeatureWire)$')", proc.stdout)
            eval_proc = subprocess.run(
                ["bash", "-euo", "pipefail", "-c", proc.stdout + '\nprintf "%s|%s|%s\\n" "$run_go" "${go_focused_pkgs[0]}" "${go_focused_pats[0]}"'],
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertEqual(eval_proc.stdout.strip(), "true|./internal/daemon|^(TestFeatureUnit|TestFeatureWire)$")

            # --format github-output --summary-file writes the text summary once and emits outputs on stdout.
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
