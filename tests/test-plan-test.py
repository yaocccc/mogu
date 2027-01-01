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
        "internal/filematch/concurrent.go": "package filematch\nimport \"sync\"\ntype LockBox struct { mu sync.Mutex }\nfunc (b *LockBox) Touch() { b.mu.Lock(); b.mu.Unlock() }\n",
        "internal/archtest/deps_test.go": "package archtest\nimport \"testing\"\nfunc TestArch(t *testing.T) {}\n",
        **{f"web/e2e/{p.name}": "" for p in (REPO_ROOT / "web/e2e").glob("*.spec.mjs")},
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
                "internal/daemon/route_state_wire_test.go": "//go:build linux\n\npackage daemon_test\n",
                "internal/daemon/binding_close_test.go": "package daemon\n",
                "internal/daemon/logical_shutdown_test.go": "package daemon\n",
                "internal/daemon/backend/stdiorpc/process.go": "package stdiorpc\nfunc Start() {}\n",
                "internal/filematch/match.go": "package filematch\nfunc Rank() {}\n",
                "internal/tui/sidebar.go": "package tui\nfunc Render() {}\n",
            })

            # Test-only edit -> runs that package + archtest, no race, no E2E.
            test_only = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/feature_test.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(test_only["go"]["mode"], "test")
            self.assertFalse(test_only["e2e"]["run"])
            self.assertEqual([p["pkg"] for p in test_only["go"]["packages"]], ["./internal/archtest", "./internal/daemon"])

            # Session-lifecycle file -> auto race + mapped E2E.
            hub = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/server.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(hub["go"]["mode"], "test-race")
            self.assertEqual(hub["e2e"]["specs"], ["e2e/journey.spec.mjs", "e2e/smoke.spec.mjs"])

            # Concurrency primitives in file -> auto race.
            conc = tp.build_plan(
                root, [{"status": "M", "path": "internal/filematch/concurrent.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(conc["go"]["mode"], "test-race")
            self.assertTrue(any("concurrency primitives" in r for r in conc["go"]["race_reasons"]))

            # Lifecycle packages and daemon lifecycle tests keep race coverage.
            for rel in ("internal/daemon/execution/controller.go", "internal/daemon/backend/stdiorpc/process.go",
                        "internal/daemon/route_state_wire_test.go", "internal/daemon/binding_close_test.go",
                        "internal/daemon/logical_shutdown_test.go"):
                plan = tp.build_plan(root, [{"status": "M", "path": rel}], "HEAD", skip_go_list=True)
                self.assertEqual(plan["go"]["mode"], "test-race", rel)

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
                root, [{"status": "M", "path": "internal/filematch/concurrent.go"}], "HEAD", race_opt="0", skip_go_list=True
            )
            self.assertEqual(forced_off["go"]["mode"], "test")

            # Consolidated receipt projection keeps the source-path union plus lost-ACK observation without changing sibling paths.
            delivery_specs = ["e2e/agy-live.spec.mjs", "e2e/composer.spec.mjs", "e2e/direct-send.spec.mjs"]
            smoke_spec = ["e2e/smoke.spec.mjs"]
            receipt_cases = (
                ("internal/daemon/receipt_projection.go", delivery_specs + ["e2e/multi-backend.spec.mjs"] + smoke_spec),
                ("internal/daemon/route_receipt.go", delivery_specs),
                ("internal/daemon/route_state.go", delivery_specs),
                ("internal/daemon/route_wire.go", smoke_spec),
            )
            write_files(root, {rel: "package daemon\n" for rel, _ in receipt_cases})
            for rel, want_specs in receipt_cases:
                with self.subTest(path=rel):
                    plan = tp.build_plan(root, [{"status": "M", "path": rel}], "HEAD", skip_go_list=True)
                    self.assertEqual(plan["go"]["mode"], "test-race")
                    self.assertEqual([p["pkg"] for p in plan["go"]["packages"]], ["./internal/archtest", "./internal/daemon"])
                    self.assertTrue(plan["e2e"]["run"])
                    self.assertFalse(plan["e2e"]["all"])
                    self.assertEqual(plan["e2e"]["specs"], want_specs)

    def test_daemon_feature_packages(self):
        # A change confined to a moved implementation still exercises its
        # daemon callers under -race and the same dedicated browser suite.
        for pkg, spec in (("preview", "file-preview"), ("worktree", "worktrees")):
            with self.subTest(pkg=pkg), tempfile.TemporaryDirectory() as d:
                root = Path(d)
                make_fixture(root)
                path = f"internal/daemon/{pkg}/feature.go"
                write_files(root, {
                    "go.mod": "module example.invalid/features\n\ngo 1.26\n",
                    "internal/daemon/feature.go": f'package daemon\nimport _ "example.invalid/features/internal/daemon/{pkg}"\n',
                    path: f"package {pkg}\n",
                })
                plan = tp.build_plan(root, [{"status": "M", "path": path}], "HEAD")
                self.assertEqual(plan["e2e"]["specs"], [f"e2e/{spec}.spec.mjs"])
                self.assertEqual({p["pkg"]: p["mode"] for p in plan["go"]["packages"]}, {
                    "./internal/archtest": "test", "./internal/daemon": "test-race",
                    f"./internal/daemon/{pkg}": "test-race",
                })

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

    def test_web_related_css_delete_rename_and_e2e(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            write_files(root, {
                "web/src/features/help/shortcuts.ts": "export const x = 1\n",
                "web/src/features/help/shortcuts.test.ts": "",
                "web/tests/markdown.test.ts": "",
                "web/src/styles/theme.css": "",
                "web/e2e/renamed.spec.mjs": "",
            })

            src = tp.build_plan(
                root, [{"status": "M", "path": "web/src/features/help/shortcuts.ts"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(src["web"]["mode"], "related")
            self.assertEqual(src["web"]["related_files"], ["src/features/help/shortcuts.ts"])
            self.assertEqual(
                src["web"]["test_files"],
                ["tests/backend-boundary.test.ts", "tests/security.test.ts", "tests/themes.test.ts"],
            )
            self.assertTrue(src["web"]["typecheck"])
            self.assertEqual(src["e2e"]["specs"], ["e2e/journey.spec.mjs", "e2e/smoke.spec.mjs"])

            no_e2e = tp.build_plan(
                root,
                [{"status": "M", "path": "web/src/features/help/shortcuts.ts"}],
                "HEAD",
                e2e_opt="0",
                skip_go_list=True,
            )
            self.assertFalse(no_e2e["e2e"]["run"])
            self.assertTrue(no_e2e["e2e"]["skipped_by_flag"])

            ut = tp.build_plan(
                root, [{"status": "M", "path": "web/src/features/help/shortcuts.test.ts"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(ut["web"]["mode"], "files")
            self.assertEqual(ut["web"]["test_files"], ["src/features/help/shortcuts.test.ts", "tests/themes.test.ts"])
            self.assertTrue(ut["web"]["typecheck"])
            self.assertFalse(ut["web"]["build"])
            self.assertFalse(ut["e2e"]["run"])

            css = tp.build_plan(
                root, [{"status": "M", "path": "web/src/styles/theme.css"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(css["web"]["mode"], "files")
            self.assertEqual(css["web"]["test_files"], ["tests/backend-boundary.test.ts", "tests/themes.test.ts"])
            self.assertFalse(css["web"]["typecheck"])
            self.assertEqual(css["e2e"]["specs"], ["e2e/themes.spec.mjs"])

            ren = tp.build_plan(
                root,
                [{
                    "status": "R",
                    "old_path": "web/src/features/sidebar/old.ts",
                    "path": "web/src/features/help/shortcuts.ts",
                }],
                "HEAD",
                skip_go_list=True,
            )
            self.assertEqual(ren["web"]["mode"], "all")
            self.assertEqual(
                ren["e2e"]["specs"],
                ["e2e/archive.spec.mjs", "e2e/journey.spec.mjs", "e2e/mobile-nav.spec.mjs", "e2e/sidebar-history.spec.mjs", "e2e/sidebar.spec.mjs", "e2e/smoke.spec.mjs", "e2e/worktrees.spec.mjs"],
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

            # An unrelated import match must not hide a second source with
            # no resolvable tests. Likewise a vanished spec cannot just drop out.
            sources = [{"status": "M", "path": "web/src/features/help/shortcuts.ts"}]
            (root / "web/e2e/journey.spec.mjs").unlink()
            self.assertTrue(tp.build_plan(root, sources, "HEAD")["e2e"]["all"])
            write_files(root, {"web/src/lib/new.ts": ""})
            sources.append({"status": "A", "path": "web/src/lib/new.ts"})
            broad = tp.build_plan(root, sources, "HEAD")
            self.assertEqual(broad["web"]["mode"], "all")
            self.assertTrue(tp.map_web_e2e("web/src/lib/new.ts")[0])

    def test_web_dedicated_single_file_e2e_rules(self):
        cases = (
            ("web/src/stores/worktrees.ts", ("e2e/worktrees.spec.mjs",)),
            ("web/src/lib/pairing.ts", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/lib/daemonurl.ts", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/lib/fileLinks.ts", ("e2e/file-preview.spec.mjs", "e2e/transcript.spec.mjs")),
            ("web/src/stores/daemons.ts", ("e2e/daemons.spec.mjs", "e2e/sidebar.spec.mjs")),
            ("web/src/stores/daemon.ts", ("e2e/daemons.spec.mjs", "e2e/sidebar.spec.mjs")),
            ("web/src/stores/pluginSummaries.ts", ("e2e/summary.spec.mjs",)),
            ("web/src/stores/routes.ts", ("e2e/multi-backend.spec.mjs", "e2e/composer.spec.mjs")),
            ("web/src/stores/modelPreviews.ts", ("e2e/multi-backend.spec.mjs", "e2e/composer.spec.mjs")),
            ("web/src/stores/prefs.ts", ("e2e/themes.spec.mjs", "e2e/thoughts.spec.mjs", "e2e/shell.spec.mjs")),
            ("web/src/stores/active.ts", ("e2e/sidebar.spec.mjs", "e2e/daemons.spec.mjs")),
            ("web/src/protocol/auth.ts", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/protocol/secure.mjs", ("e2e/daemons.spec.mjs", "e2e/secure.spec.mjs")),
            ("web/src/lib/markdown.ts", ("e2e/transcript.spec.mjs", "e2e/shell.spec.mjs")),
            ("web/src/lib/viewport.ts", ("e2e/viewport.spec.mjs", "e2e/transcript.spec.mjs", "e2e/mobile-composer.spec.mjs")),
            ("web/src/lib/images.ts", ("e2e/composer.spec.mjs", "e2e/transcript.spec.mjs")),
            ("web/src/lib/quota.ts", ("e2e/sidebar.spec.mjs",)),
            ("web/src/lib/recent.ts", ("e2e/sidebar.spec.mjs", "e2e/archive.spec.mjs")),
            ("web/src/lib/toolStatus.ts", ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
            ("web/src/ui/Markdown.vue", ("e2e/transcript.spec.mjs", "e2e/shell.spec.mjs")),
            ("web/src/ui/ToolFrame.vue", ("e2e/tools.spec.mjs", "e2e/worker.spec.mjs")),
        )
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            extra_specs = {
                "web/e2e/daemons.spec.mjs": "",
                "web/e2e/secure.spec.mjs": "",
                "web/e2e/composer.spec.mjs": "",
                "web/e2e/mobile-composer.spec.mjs": "",
                "web/e2e/viewport.spec.mjs": "",
                "web/e2e/shell.spec.mjs": "",
                "web/e2e/thoughts.spec.mjs": "",
                "web/e2e/summary.spec.mjs": "",
            }
            write_files(root, extra_specs | {path: "export {}\n" for path, _ in cases})
            for path, want_specs in cases:
                with self.subTest(path=path):
                    plan = tp.build_plan(root, [{"status": "M", "path": path}], "HEAD", skip_go_list=True)
                    self.assertTrue(plan["e2e"]["run"])
                    self.assertFalse(plan["e2e"]["all"], f"{path} unexpectedly expanded to all E2E")
                    for spec in want_specs:
                        self.assertIn(spec, plan["e2e"]["specs"], f"{path} missed {spec}: got {plan['e2e']['specs']}")

    def test_dedicated_browser_boundaries(self):
        # Shared UI also has geometry/keyboard assertions outside its primary spec.
        for path, specs in (
            ("features/sidebar/SectionHeading.vue", ("archive", "mobile-nav", "sidebar-history", "sidebar", "worktrees")),
            ("features/settings/SettingsModal.vue", ("plugin-panel", "shell", "sidebar", "smoke", "themes", "thoughts")),
            ("features/sidebar/WorktreeCreate.vue", ("worktrees",)),
            ("features/dialogs/QuestionnaireDialog.vue", ("questionnaire",)),
            ("stores/submissions.ts", ("agy-live", "composer", "direct-send", "mobile-composer", "multi-backend")),
        ):
            with self.subTest(path=path):
                source = "web/src/" + path
                self.assertTrue((REPO_ROOT / source).is_file())
                plan = tp.build_plan(REPO_ROOT, [{"status": "M", "path": source}], "HEAD")
                self.assertEqual(plan["e2e"]["specs"], [f"e2e/{spec}.spec.mjs" for spec in specs])
                self.assertTrue(plan["web"]["typecheck"])
                self.assertIn("tests/security.test.ts", plan["web"]["test_files"])

    def test_quota_uses_settings_and_sidebar(self):
        for path in ("usage.go", "quota/requests.go", "plugin_usage.go", "plugin_usage_state.go"):
            with self.subTest(path=path):
                self.assertEqual(tp.map_go_e2e("internal/daemon/" + path), ["e2e/sidebar.spec.mjs"])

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
                "internal/daemon/plugin/host.go": "package plugin\n",
                "internal/tui/viewport_test.go": "package tui\nimport \"testing\"\nfunc TestViewport(t *testing.T) {}\n",
                "examples/plugins/devFlow.lua": "",
                "tests/fixtures/transcript.json": "{}",
                "tests/fake_agy_acp.py": "",
                "web/e2e/secure.spec.mjs": "",
                "web/src/protocol/types.generated.ts": "export const PROTOCOL_VERSION = 12\n",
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

            agy_store = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/backend/agy/store/store.go"}], "HEAD", skip_go_list=True
            )
            self.assertEqual(agy_store["go"]["mode"], "test-race")

            fake_agy = tp.build_plan(root, [{"status": "M", "path": "tests/fake_agy_acp.py"}], "HEAD", skip_go_list=True)
            self.assertFalse(fake_agy["go"]["full"])
            self.assertTrue(fake_agy["first_run"]["run"])
            self.assertIn("e2e/agy-live.spec.mjs", fake_agy["e2e"]["specs"])
            self.assertIn("./internal/daemon/backend/agy/store", [p["pkg"] for p in fake_agy["go"]["packages"]])

            backend = tp.build_plan(
                root, [{"status": "M", "path": "internal/daemon/backend/quartz.go"}], "HEAD", skip_go_list=True
            )
            self.assertIn("tests/backend-boundary.test.ts", backend["web"]["test_files"])

            lua = tp.build_plan(root, [{"status": "M", "path": "examples/plugins/devFlow.lua"}], "HEAD", skip_go_list=True)
            self.assertTrue(lua["docs"]["run"])
            self.assertFalse(lua["e2e"]["run"])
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

            (root / "a/a.go").write_text("package a\nfunc A() int { return 2 }\n", encoding="utf-8")
            label, changes, missing = tp.collect_git_changes(root, None, None)
            self.assertFalse(missing)
            plan = tp.build_plan(root, changes, label)
            pkgs = [p["pkg"] for p in plan["go"]["packages"]]
            self.assertEqual(pkgs, ["./a", "./b"])
            self.assertIn("reverse dependency of ./a", tp.format_text(plan))

            # Test-only edit -> NO reverse dependent b/.
            subprocess.run(["git", "checkout", "--", "a/a.go"], cwd=root, check=True)
            (root / "a/a_test.go").write_text(
                "package a\nimport \"testing\"\nfunc TestA(t *testing.T) { if A() != 1 { t.Fatal() } }\n",
                encoding="utf-8",
            )
            label, changes, _ = tp.collect_git_changes(root, None, None)
            test_only = tp.build_plan(root, changes, label)
            self.assertEqual([p["pkg"] for p in test_only["go"]["packages"]], ["./a"])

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
            self.assertEqual([p["pkg"] for p in rplan["go"]["packages"]], ["./a"])
            gh_out = tp.format_github_output(rplan)
            self.assertIn("go=true", gh_out)
            self.assertIn("e2e=false", gh_out)

    def test_go_body_focus_and_conservative_fallback(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            path = "internal/daemon/feature_test.go"
            original = (root / path).read_text() + """
func helper() { go func(){}() }
func TestFeature(t *testing.T) {}
func TestPeer(t *testing.T) { helper() }
"""
            write_files(root, {path: original, "go.mod": "module example.invalid/focus\n\ngo 1.26\n"})
            init_git(root)

            def plan_for(src, **kwargs):
                write_files(root, {path: src})
                label, changes, _ = tp.collect_git_changes(root, None, None)
                return tp.build_plan(root, changes, label, **kwargs)

            edit = original.replace("TestFeature(t *testing.T) {}", "TestFeature(t *testing.T) { t.Log(1) }")
            focused = plan_for(edit)
            self.assertEqual([p["pkg"] for p in focused["go"]["packages"]], ["./internal/daemon"])
            self.assertEqual(focused["go"]["packages"][0]["select"], ["TestFeature"])
            self.assertIn("TestFeature", tp.format_text(focused))
            # An unchanged concurrent helper must not turn unrelated cases into a race run.
            self.assertEqual(focused["go"]["mode"], "test")
            both = edit.replace("{ helper() }", "{ go helper() }")
            cases = plan_for(both)["go"]["packages"][0]
            self.assertEqual(cases["select"], ["TestFeature", "TestPeer"])
            self.assertEqual(cases["mode"], "test-race")
            self.assertEqual(plan_for(both, race_opt="0")["go"]["mode"], "test")
            self.assertEqual(plan_for(edit, race_opt="1")["go"]["mode"], "test-race")
            helper = plan_for(edit.replace("go func", "defer func"))["go"]["packages"]
            self.assertEqual(helper[0]["select"], ["TestFeature", "TestPeer"])
            self.assertEqual(helper[0]["mode"], "test-race")
            for src in (edit.replace("package daemon", "package daemon_test"),
                        edit + "func TestOther(t *testing.T) {}\n", edit + "invalid"):
                broad = plan_for(src)
                self.assertEqual([p["pkg"] for p in broad["go"]["packages"]], ["./internal/archtest", "./internal/daemon"])
                self.assertFalse(any(p["select"] for p in broad["go"]["packages"]))
                self.assertIn("whole package", tp.format_text(broad))

            # Compare against the actual merge base, not HEAD. Do not analyse a
            # dirty checkout in place of the committed endpoint of a CI range.
            plan_for(edit)
            subprocess.run(["git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid",
                            "commit", "-qam", "body"], cwd=root, check=True)
            for base, span in (("HEAD~1", None), (None, "HEAD~1...HEAD")):
                label, changes, _ = tp.collect_git_changes(root, base, span)
                selected = tp.build_plan(root, changes, label)["go"]["packages"]
                self.assertEqual(selected[0]["select"], ["TestFeature"])
            plan_for(both)
            label, changes, _ = tp.collect_git_changes(root, None, "HEAD~1...HEAD")
            self.assertFalse(any(p["select"] for p in tp.build_plan(root, changes, label)["go"]["packages"]))
            # Extra non-Go obligations dominate case narrowing.
            label, changes, _ = tp.collect_git_changes(root, None, None)
            changes.append({"status": "M", "path": "tests/fake_rpc.py"})
            self.assertFalse(any(p["select"] for p in tp.build_plan(root, changes, label)["go"]["packages"]))

    def test_removed_synchronization_and_test_only_import_edge(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            write_files(root, {
                "go.mod": "module example.invalid/edges\n\ngo 1.26\n",
                "model/model.go": 'package model\nimport "sync"\nvar mu sync.Mutex\n',
                "ui/ui.go": "package ui\n",
                "ui/ui_test.go": 'package ui\nimport _ "example.invalid/edges/model"\n',
                "app/app.go": 'package app\nimport _ "example.invalid/edges/ui"\n',
                "app/app_test.go": "package app\n",
            })
            init_git(root)
            write_files(root, {"model/model.go": "package model\n"})
            label, changes, _ = tp.collect_git_changes(root, None, None)
            packages = tp.build_plan(root, changes, label)["go"]["packages"]
            # ui tests depend on model, but the ui library consumed by app does not.
            self.assertEqual([(p["pkg"], p["mode"]) for p in packages],
                             [("./model", "test-race"), ("./ui", "test")])

    def test_testless_pty_consumers_are_compiled_and_vetted(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            screen = "tests/internal/ptyscreen/screen.go"
            consumer = 'package main\nimport "github.com/yaocccc/mogu/tests/internal/ptyscreen"\nfunc main() { ptyscreen.Text() }\n'
            write_files(root, {
                "go.mod": "module github.com/yaocccc/mogu\n\ngo 1.26\n",
                screen: "package ptyscreen\nfunc Text() {}\n",
                "tests/ptyshot/main.go": consumer,
                "tests/multi-backend/terminal/main.go": consumer,
            })
            init_git(root)
            write_files(root, {screen: "package ptyscreen\n"})
            label, changes, _ = tp.collect_git_changes(root, None, None)
            plan = tp.build_plan(root, changes, label)
            expected = ["./internal/archtest", "./tests/internal/ptyscreen", "./tests/multi-backend/terminal", "./tests/ptyshot"]
            self.assertEqual(plan["go"]["vet_pkgs"], expected)
            self.assertEqual([(p["pkg"], p["mode"], p["select"]) for p in plan["go"]["packages"]],
                             [(pkg, "test", []) for pkg in expected])
            self.assertFalse(plan["e2e"]["run"])

    def test_sidebar_rules_select_tui_consumers_without_web_e2e(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            path = "internal/tui/sidebar/order.go"
            write_files(root, {
                "go.mod": "module example.invalid/scope\n\ngo 1.26\n",
                path: "package sidebar\nfunc Order() int { return 1 }\n",
                "internal/tui/sidebar_projection.go": 'package tui\nimport _ "example.invalid/scope/internal/tui/sidebar"\n',
                "cmd/mogu/main.go": 'package main\nimport _ "example.invalid/scope/internal/tui"\nfunc main() {}\n',
            })
            init_git(root)
            write_files(root, {path: "package sidebar\nfunc Order() int { return 2 }\n"})
            label, changes, _ = tp.collect_git_changes(root, None, None)
            plan = tp.build_plan(root, changes, label)
            expected = ["./cmd/mogu", "./internal/archtest", "./internal/tui", "./internal/tui/sidebar"]
            self.assertEqual(plan["go"]["vet_pkgs"], expected)
            self.assertEqual([(p["pkg"], p["mode"], p["select"]) for p in plan["go"]["packages"]],
                             [(pkg, "test", []) for pkg in expected])
            self.assertFalse(plan["e2e"]["run"])

    def test_production_body_keeps_whole_consumers_and_local_race_scope(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            write_files(root, {
                "go.mod": "module example.invalid/scope\n\ngo 1.26\n",
                "internal/daemon/idle.go": "package daemon\nfunc finishCheck() bool { return true }\n",
                "internal/tui/render/sidebar.go": "package render\ntype SidebarLayout struct{}\n"
                    "func (SidebarLayout) HomeHit() bool { return true }\n",
                "internal/tui/input.go": 'package tui\nimport _ "example.invalid/scope/internal/tui/render"\n',
                "cmd/mogu/main.go": 'package main\nimport _ "example.invalid/scope/internal/tui"\nfunc main() {}\n',
            })
            init_git(root)
            for path in ("internal/daemon/idle.go", "internal/tui/render/sidebar.go"):
                p = root / path
                p.write_text(p.read_text().replace("return true", "return false"))
            label, changes, _ = tp.collect_git_changes(root, None, None)
            packages = tp.build_plan(root, changes, label)["go"]["packages"]
            self.assertEqual({p["pkg"]: p["mode"] for p in packages}, {
                "./internal/daemon": "test-race", "./internal/archtest": "test",
                "./internal/tui": "test", "./internal/tui/render": "test", "./cmd/mogu": "test",
            })
            self.assertFalse(any(p["select"] for p in packages), packages)
            for skip in (True, False):
                self.assertTrue(tp.build_plan(root, changes, label, skip_go_list=skip)["e2e"]["run"])

    def test_typed_atomic_field_keeps_race_for_production_body(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            make_fixture(root)
            path = "internal/filematch/plugins.go"
            source = ('package filematch\nimport "sync/atomic"\n'
                      'type bridge struct { enabled atomic.Bool }\n'
                      'func (b *bridge) ready() bool { return true }\n')
            write_files(root, {path: source, "go.mod": "module example.invalid/atomic\n\ngo 1.26\n"})
            init_git(root)
            write_files(root, {path: source.replace("return true", "return b.enabled.Load()")})
            label, changes, _ = tp.collect_git_changes(root, None, None)
            plan = tp.build_plan(root, changes, label)
            self.assertIn("./internal/filematch", [p["pkg"] for p in plan["go"]["packages"]
                                                  if p["mode"] == "test-race"])

    def test_cross_file_sync_in_session_owners(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            write_files(root, {
                "go.mod": "module example.invalid/owners\n\ngo 1.26\n",
                "internal/daemon/owner.go": 'package daemon\nimport "sync/atomic"\nvar probes atomic.Int32\n',
                "internal/daemon/draft.go": "package daemon\nfunc idle() bool { return true }\n",
                "internal/daemon/backend/pi/driver.go": 'package pi\nimport "sync"\nvar suspect sync.Map\n',
                "internal/daemon/backend/pi/draft.go": "package pi\nfunc fenced() bool { return true }\n",
                "internal/daemon/backend/codex/owner.go": "package codex\nfunc idle() bool { return true }\n",
            })
            init_git(root)
            write_files(root, {
                "internal/daemon/draft.go": "package daemon\nfunc idle() bool { return probes.Load() == 0 }\n",
                "internal/daemon/backend/pi/draft.go": "package pi\nfunc fenced() bool { _, ok := suspect.Load(0); return ok }\n",
                "internal/daemon/backend/codex/owner.go": "package codex\nfunc idle() bool { return false }\n",
            })
            label, changes, _ = tp.collect_git_changes(root, None, None)
            packages = tp.build_plan(root, changes, label)["go"]["packages"]
            self.assertEqual({p["pkg"] for p in packages if p["mode"] == "test-race"}, {
                "./internal/daemon", "./internal/daemon/backend/pi", "./internal/daemon/backend/codex",
            })

    def test_all_repo_e2e_specs_are_mapped(self):
        """Guard against newly added web/e2e/*.spec.mjs files being omitted from feature mappings."""
        all_specs = {f"e2e/{p.name}" for p in (REPO_ROOT / "web/e2e").glob("*.spec.mjs")}
        mapped = {spec for _, specs in (*tp.WEB_E2E_RULES, *tp.GO_E2E_RULES) for spec in specs}
        self.assertEqual(all_specs, mapped)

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
                ["bash", "-euo", "pipefail", "-c", proc.stdout + '\nprintf "%s|%s|%s\\n" "$run_go" "${go_whole_pkgs[*]}" "${go_race_pkgs[*]}"'],
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertEqual(eval_proc.stdout.strip(), "true|./internal/archtest|./internal/daemon")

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
