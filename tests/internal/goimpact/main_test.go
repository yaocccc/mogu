package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func initGitRepo(t *testing.T, root string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func findPkg(pkgs []PkgPlan, rel string) *PkgPlan {
	for i := range pkgs {
		if pkgs[i].Pkg == rel {
			return &pkgs[i]
		}
	}
	return nil
}

func bigDaemonFixture(t *testing.T, root string) {
	t.Helper()
	var testsBuf strings.Builder
	testsBuf.WriteString("package daemon\nimport (\n\t\"testing\"\n\t\"example.invalid/m/internal/proto\"\n)\n")
	testsBuf.WriteString("func helperAlpha() int { return alphaLeaf() }\n")
	testsBuf.WriteString("func TestAlphaDirect(t *testing.T) { _ = helperAlpha() }\n")
	testsBuf.WriteString("func TestWorktreeRPC(t *testing.T) { _ = proto.MethodWorktreeList }\n")
	testsBuf.WriteString("func TestPreviewStringRPC(t *testing.T) { _ = \"fs.preview\" }\n")
	for i := range 30 {
		fmt.Fprintf(&testsBuf, "func TestUnrelated%02d(t *testing.T) {}\n", i)
	}
	writeTree(t, root, map[string]string{
		"go.mod": "module example.invalid/m\n\ngo 1.26\n",
		"internal/proto/proto.go": `package proto
const (
	MethodWorktreeList = "worktree.list"
	MethodFSPreview    = "fs.preview"
	MethodOther        = "other.call"
)
type Frame struct { Method string }
`,
		"internal/daemon/server.go": `package daemon
import "example.invalid/m/internal/proto"
type Server struct{}
func (s *Server) dispatch(f proto.Frame) {
	switch f.Method {
	case proto.MethodWorktreeList:
		s.handleWorktrees()
	case proto.MethodFSPreview:
		s.handlePreview()
	default:
		s.handleOther()
	}
}
func (s *Server) handleWorktrees() {}
func (s *Server) handlePreview() {}
func (s *Server) handleOther() {}
func alphaLeaf() int { return 1 }
func ExportedPure() int { return 1 }
func ExportedUntouched() int { return 2 }
`,
		"internal/daemon/server_test.go": testsBuf.String(),
		"internal/archtest/deps_test.go": "package archtest\nimport \"testing\"\nfunc TestDependencyDirection(t *testing.T) {}\n",
	})
	initGitRepo(t, root)
}

func TestSingleTestEditAndHelperFocus(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bigDaemonFixture(t, root)

	// 1. Edit only TestUnrelated05 -> focuses ONLY ^TestUnrelated05$, skips archtest.
	p := filepath.Join(root, "internal/daemon/server_test.go")
	orig, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(orig), "func TestUnrelated05(t *testing.T) {}", "func TestUnrelated05(t *testing.T) { t.Log(\"hi\") }", 1)
	if err := os.WriteFile(p, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server_test.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Archtest.Needed {
		t.Fatalf("expected archtest skipped on test-body-only edit, got %+v", resp.Archtest)
	}
	dp := findPkg(resp.Packages, "./internal/daemon")
	if dp == nil || dp.Mode != "focused" || dp.RunPattern != "^TestUnrelated05$" {
		t.Fatalf("expected ^TestUnrelated05$, got %+v", dp)
	}

	// 2. Edit test helperAlpha -> focuses ONLY ^TestAlphaDirect$.
	editedHelper := strings.Replace(string(orig), "func helperAlpha() int { return alphaLeaf() }", "func helperAlpha() int { return alphaLeaf() + 1 }", 1)
	if err := os.WriteFile(p, []byte(editedHelper), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server_test.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	dp = findPkg(resp.Packages, "./internal/daemon")
	if dp == nil || dp.Mode != "focused" || dp.RunPattern != "^TestAlphaDirect$" {
		t.Fatalf("expected ^TestAlphaDirect$, got %+v", dp)
	}
}

func TestProdMethodDispatchSplittingAndCommentNoOp(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bigDaemonFixture(t, root)

	srvPath := filepath.Join(root, "internal/daemon/server.go")
	orig, err := os.ReadFile(srvPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Edit handleWorktrees -> only TestWorktreeRPC (via proto.MethodWorktreeList).
	edited := strings.Replace(string(orig), "func (s *Server) handleWorktrees() {}", "func (s *Server) handleWorktrees() { _ = 1 }", 1)
	if err := os.WriteFile(srvPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	dp := findPkg(resp.Packages, "./internal/daemon")
	if dp == nil || dp.Mode != "focused" || dp.RunPattern != "^TestWorktreeRPC$" {
		t.Fatalf("expected ^TestWorktreeRPC$, got %+v", dp)
	}
	if !resp.Archtest.Needed || resp.Archtest.RunPattern != "^TestBackendBoundaries$" {
		t.Fatalf("expected focused TestBackendBoundaries when prod imports unchanged, got %+v", resp.Archtest)
	}

	// 2. Edit handlePreview -> matches wire string literal "fs.preview" -> TestPreviewStringRPC.
	edited2 := strings.Replace(string(orig), "func (s *Server) handlePreview() {}", "func (s *Server) handlePreview() { _ = 2 }", 1)
	if err := os.WriteFile(srvPath, []byte(edited2), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	dp = findPkg(resp.Packages, "./internal/daemon")
	if dp == nil || dp.Mode != "focused" || dp.RunPattern != "^TestPreviewStringRPC$" {
		t.Fatalf("expected ^TestPreviewStringRPC$, got %+v", dp)
	}

	// 3. Comment-only edit -> 0 Go test packages and archtest skipped.
	editedComment := "// just a comment\n" + string(orig)
	if err := os.WriteFile(srvPath, []byte(editedComment), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Packages) != 0 || resp.Archtest.Needed {
		t.Fatalf("expected comment-only no-op, got pkgs=%+v arch=%+v", resp.Packages, resp.Archtest)
	}
}

func TestTestImportsOneHopAndExportedSymbolPruning(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":                   "module example.invalid/m\n\ngo 1.26\n",
		"pkg/leaf/leaf.go":         "package leaf\nfunc Used() int { return 1 }\nfunc Unused() int { return 2 }\nfunc privateHelper() int { return 3 }\n",
		"pkg/leaf/leaf_test.go":    "package leaf\nimport \"testing\"\nfunc TestLeaf(t *testing.T) { _ = privateHelper() }\n",
		"pkg/mid/mid.go":           "package mid\nfunc Mid() int { return 1 }\n",
		"pkg/mid/mid_test.go":      "package mid_test\nimport (\n\t\"testing\"\n\t\"example.invalid/m/pkg/leaf\"\n)\nfunc TestMid(t *testing.T) { _ = leaf.Used() }\n",
		"pkg/downstream/d.go":      "package downstream\nimport \"example.invalid/m/pkg/mid\"\nfunc D() int { return mid.Mid() }\n",
		"pkg/downstream/d_test.go": "package downstream\nimport \"testing\"\nfunc TestD(t *testing.T) { _ = D() }\n",
		"pkg/produser/u.go":        "package produser\nimport \"example.invalid/m/pkg/leaf\"\nfunc U() int { return leaf.Used() }\n",
		"pkg/produser/u_test.go":   "package produser\nimport \"testing\"\nfunc TestU(t *testing.T) { _ = U() }\n",
		"pkg/otheruser/o.go":       "package otheruser\nimport \"example.invalid/m/pkg/leaf\"\nfunc O() int { return leaf.Unused() }\n",
		"pkg/otheruser/o_test.go":  "package otheruser\nimport \"testing\"\nfunc TestO(t *testing.T) { _ = O() }\n",
	})
	initGitRepo(t, root)

	// 1. Edit leaf.Used -> selects leaf, produser, and 1-hop test revdep mid,
	//    NOT downstream (must NOT walk through mid's TestImports!) and NOT otheruser!
	p := filepath.Join(root, "pkg/leaf/leaf.go")
	orig, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(orig), "return 1", "return 10", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "pkg/leaf/leaf.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, pp := range resp.Packages {
		got = append(got, pp.Pkg)
	}
	want := []string{"./pkg/leaf", "./pkg/mid", "./pkg/produser"}
	if !slices.Equal(got, want) {
		t.Fatalf("revdeps = %v, want %v", got, want)
	}

	// 2. Edit unexported privateHelper unreachable from exported symbols -> ONLY ./pkg/leaf!
	if err := os.WriteFile(p, []byte(strings.Replace(string(orig), "return 3", "return 30", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "pkg/leaf/leaf.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, pp := range resp.Packages {
		got = append(got, pp.Pkg)
	}
	if !slices.Equal(got, []string{"./pkg/leaf"}) {
		t.Fatalf("unexported-only edit expanded revdeps: got %v", got)
	}
}

func TestBackendBridgeIsolationAndPerPackageRace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	var daemonTests strings.Builder
	daemonTests.WriteString("package daemon_test\nimport (\n\t\"testing\"\n\t\"example.invalid/m/internal/daemon/backend\"\n)\n")
	daemonTests.WriteString("func TestQuartzWire(t *testing.T) { _ = \"quartz\" }\n")
	daemonTests.WriteString("func TestRegistryAll(t *testing.T) { _ = backend.Factories() }\n")
	for i := range 30 {
		fmt.Fprintf(&daemonTests, "func TestNeutral%02d(t *testing.T) {}\n", i)
	}
	writeTree(t, root, map[string]string{
		"go.mod":                                        "module example.invalid/m\n\ngo 1.26\n",
		"internal/daemon/backend/factory.go":            "package backend\nfunc Factories() []string { return nil }\n",
		"internal/daemon/backend/factory_test.go":       "package backend\nimport \"testing\"\nfunc TestFactory(t *testing.T) {}\n",
		"internal/daemon/backend/quartz.go":             "package backend\nimport \"example.invalid/m/internal/daemon/backend/quartz\"\nfunc init() { _ = quartz.New() }\n",
		"internal/daemon/backend/quartz/driver.go":      "package quartz\nimport \"sync\"\ntype D struct { mu sync.Mutex }\nfunc New() *D { return &D{} }\nfunc (d *D) Run() { d.mu.Lock(); d.mu.Unlock() }\n",
		"internal/daemon/backend/quartz/driver_test.go": "package quartz\nimport \"testing\"\nfunc TestQuartzDriver(t *testing.T) { New().Run() }\n",
		"internal/daemon/server.go":                     "package daemon\nimport \"example.invalid/m/internal/daemon/backend\"\nfunc Boot() { _ = backend.Factories() }\n",
		"internal/daemon/server_test.go":                daemonTests.String(),
		"internal/tui/render/render.go":                 "package render\nfunc Draw() string { return \"ok\" }\n",
		"internal/tui/render/render_test.go":            "package render\nimport \"testing\"\nfunc TestDraw(t *testing.T) { _ = Draw() }\n",
		"internal/archtest/deps_test.go":                "package archtest\nimport \"testing\"\nfunc TestDependencyDirection(t *testing.T) {}\n",
	})
	initGitRepo(t, root)

	// 1. Edit quartz/driver.go body only -> isolates internal/daemon to Quartz+Registry tests,
	//    skips archtest (inside backend/ with unchanged imports), runs with race.
	qp := filepath.Join(root, "internal/daemon/backend/quartz/driver.go")
	orig, _ := os.ReadFile(qp)
	if err := os.WriteFile(qp, []byte(strings.Replace(string(orig), "d.mu.Unlock()", "defer d.mu.Unlock()", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/backend/quartz/driver.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Archtest.Needed {
		t.Fatalf("expected archtest skipped on backend/ body-only edit, got %+v", resp.Archtest)
	}
	dp := findPkg(resp.Packages, "./internal/daemon")
	if dp == nil || dp.Mode != "focused" || dp.RunPattern != "^(TestQuartzWire|TestRegistryAll)$" || !dp.Race {
		t.Fatalf("expected focused backend bridge + race for daemon, got %+v", dp)
	}

	// 2. Also edit pure tui/render/render.go -> quartz+daemon get race=true, tui/render gets race=false!
	rp := filepath.Join(root, "internal/tui/render/render.go")
	if err := os.WriteFile(rp, []byte("package render\nfunc Draw() string { return \"v2\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = analyze(root, Request{
		Changes: []Change{
			{Status: "M", Path: "internal/daemon/backend/quartz/driver.go"},
			{Status: "M", Path: "internal/tui/render/render.go"},
		},
		GOOS: "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	rpkg := findPkg(resp.Packages, "./internal/tui/render")
	qpkg := findPkg(resp.Packages, "./internal/daemon/backend/quartz")
	if rpkg == nil || rpkg.Race {
		t.Fatalf("expected pure tui/render to have race=false, got %+v", rpkg)
	}
	if qpkg == nil || !qpkg.Race {
		t.Fatalf("expected concurrent quartz to have race=true, got %+v", qpkg)
	}
}

func TestArchtestOnTestImportChangeAndConservativeFallbacks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bigDaemonFixture(t, root)

	// 1. Changing imports in a *_test.go file outside backend/ MUST trigger TestBackendBoundaries!
	tp := filepath.Join(root, "internal/daemon/server_test.go")
	origTest, _ := os.ReadFile(tp)
	withExtraImp := strings.Replace(string(origTest), "\"testing\"", "\"testing\"\n\t\"strings\"", 1)
	withExtraImp = strings.Replace(withExtraImp, "func TestUnrelated05(t *testing.T) {}", "func TestUnrelated05(t *testing.T) { _ = strings.TrimSpace(\"x\") }", 1)
	if err := os.WriteFile(tp, []byte(withExtraImp), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server_test.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Archtest.Needed || resp.Archtest.RunPattern != "^TestBackendBoundaries$" {
		t.Fatalf("expected ^TestBackendBoundaries$ when test imports change, got %+v", resp.Archtest)
	}
	// Restore test file.
	if err := os.WriteFile(tp, origTest, 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Modifying only one case arm inside Server.dispatch focuses ONLY that RPC method!
	sp := filepath.Join(root, "internal/daemon/server.go")
	origSrv, _ := os.ReadFile(sp)
	editedArm := strings.Replace(string(origSrv), "s.handleWorktrees()", "s.handleWorktrees(); _ = 1", 1)
	if err := os.WriteFile(sp, []byte(editedArm), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	dp := findPkg(resp.Packages, "./internal/daemon")
	if dp == nil || dp.Mode != "focused" || dp.RunPattern != "^TestWorktreeRPC$" {
		t.Fatalf("expected dispatch case-arm split ^TestWorktreeRPC$, got %+v", dp)
	}

	// 3. Adding init() forces conservative whole-package fallback!
	withInit := string(origSrv) + "\nfunc init() {}\n"
	if err := os.WriteFile(sp, []byte(withInit), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err = analyze(root, Request{
		Changes: []Change{{Status: "M", Path: "internal/daemon/server.go"}},
		GOOS:    "linux", GOARCH: "amd64",
	})
	if err != nil {
		t.Fatal(err)
	}
	dp = findPkg(resp.Packages, "./internal/daemon")
	if dp == nil || dp.Mode != "package" {
		t.Fatalf("expected whole-package fallback on init() change, got %+v", dp)
	}
}
