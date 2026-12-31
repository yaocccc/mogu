package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// Only these test entry points assemble native fixtures. Match exact packages,
// not trees: new backend subpackages are private to the backend layer by default.
var fixtureImports = map[string][]string{
	"internal/daemon/native_assembly_test.go": {"pi", "pi/runtime", "pi/session"},
	"internal/daemon/wire_assembly_test.go":   {"pi", "codex"},
}

func isTestSource(path string) bool {
	switch path {
	case "cmd/mogud/testdata/native-wire.go", "tests/multi-backend/rollback-probe.go":
		return true
	}
	return strings.HasSuffix(path, "_test.go")
}

const backendDir = "internal/daemon/backend"

// Both guards use backend/<kind>.go; TestFactoryFiles checks linked kinds.
func backendKinds(t *testing.T, root fs.FS) []string {
	t.Helper()
	files, err := fs.ReadDir(root, backendDir)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, file := range files {
		name := file.Name()
		kind, ok := strings.CutSuffix(name, ".go")
		if file.Type().IsRegular() && ok && name != "factory.go" && name != "index.go" && !strings.HasSuffix(name, "_test.go") {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func backendNames(kinds []string) *regexp.Regexp {
	names := []string{"openai", "claude", "anthropic", "gemini", "openrouter", "deepseek", "mistral", "gpt", "google", "antigravity"}
	for _, kind := range kinds {
		names = append(names, regexp.QuoteMeta(kind))
	}
	// Only ASCII letters and digits join words: .pi, foo_pi and CODEX_HOME count.
	return regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?i:(` + strings.Join(names, "|") + `))(?:[^A-Za-z0-9]|$)`)
}

// Consume escaped backslashes in pairs before treating \b as a separator.
var regexpBoundary = regexp.MustCompile(`\\\\|\\b`)

func TestBackendBoundaries(t *testing.T) {
	for _, problem := range backendViolations(t, os.DirFS("../..")) {
		t.Error(problem)
	}
}

// Walk source rather than go list: test imports, untracked files and other
// targets' build constraints must not hide direct backend dependencies.
func backendViolations(t *testing.T, root fs.FS) []string {
	t.Helper()
	kinds := backendKinds(t, root)
	names := backendNames(kinds)
	var problems []string
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch path {
			case ".worktrees", "web/dist", "web/.vite":
				return fs.SkipDir
			}
			if entry.Name() == ".git" || entry.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s: cannot check non-regular Go source", path)
		}
		src, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		problems = append(problems, backendFileViolations(t, path, src, names, kinds)...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return problems
}

func backendFileViolations(t *testing.T, filename string, src []byte, names *regexp.Regexp, kinds []string) []string {
	t.Helper()
	dir := path.Dir(filename)
	inside := covers(backendDir, dir)
	if inside && isTestSource(filename) {
		return nil // adapter fixtures may exercise the controller directly
	}
	mode := parser.SkipObjectResolution
	if inside || isTestSource(filename) {
		mode |= parser.ImportsOnly
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, mode)
	if err != nil {
		t.Fatal(err)
	}
	value := func(lit *ast.BasicLit) string {
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("%s: %v", fset.PositionFor(lit.Pos(), false), err)
		}
		return s
	}
	var problems []string
	if inside {
		// The root package links all factories, but only <kind>.go may
		// import its adapter. Check files ignored by the current build too.
		pkg := module + "/" + dir
		if dir == backendDir {
			pkg += "/" + strings.TrimSuffix(path.Base(filename), ".go")
		}
		r := adapterRule(pkg, kinds)
		for _, spec := range file.Imports {
			imp := value(spec.Path)
			if r.forbidden(pkg, imp) != "" {
				problems = append(problems, fmt.Sprintf("%s: imports %q; %s", fset.PositionFor(spec.Path.Pos(), false), imp, r.Reason))
			}
		}
		return problems
	}
	// At assertions and type switches, compose named ports rather than
	// introducing optional methods (including in embedded interfaces).
	checkPorts := dir == "internal/daemon" || covers("internal/daemon/execution", dir) || covers("internal/daemon/catalog", dir)
	checkPort := func(expr ast.Expr) {
		it, ok := ast.Unparen(expr).(*ast.InterfaceType)
		if !checkPorts || !ok {
			return
		}
		for node := range ast.Preorder(it) {
			// Only method signatures omit the func keyword.
			if sig, ok := node.(*ast.FuncType); ok && !sig.Func.IsValid() {
				problems = append(problems, fmt.Sprintf("%s: use a named driver capability or local port", fset.PositionFor(node.Pos(), false)))
				break
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ImportSpec:
			imp := value(n.Path)
			sub, ok := strings.CutPrefix(imp, daemonPath+"backend/")
			if ok && sub != "tooldefs" && !slices.Contains(fixtureImports[filename], sub) {
				problems = append(problems, fmt.Sprintf("%s: imports %q; use the neutral backend API or a test fixture assembly helper",
					fset.PositionFor(n.Path.Pos(), false), imp))
			}
			return false // import paths aren't production string literals
		case *ast.TypeAssertExpr:
			checkPort(n.Type)
		case *ast.CaseClause:
			for _, typ := range n.List {
				checkPort(typ)
			}
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				return false
			}
			s := value(n)
			if strings.Contains(s, `\b`) {
				s = regexpBoundary.ReplaceAllString(s, " ")
			}
			if match := names.FindStringSubmatch(s); match != nil {
				problems = append(problems, fmt.Sprintf("%s: backend/provider name %q in string literal; use capabilities or backend-provided data",
					fset.PositionFor(n.Pos(), false), match[1]))
			}
		}
		return true
	})
	return problems
}

func TestBackendBoundaryGuard(t *testing.T) {
	imp := func(pkg string) string { return `import _ "` + daemonPath + pkg + `"` }
	for _, tt := range []struct{ path, code, want string }{
		{"internal/daemon/backend/pi.go", imp("backend/pi"), ""},
		{"internal/daemon/backend/quartz.go", imp("backend/quartz/native"), ""},
		{"internal/daemon/backend/quartz.go", imp("backend/pi"), "backend/pi"},
		{"internal/daemon/backend/factory.go", imp("backend/codex"), "backend/codex"},
		{"internal/daemon/backend/quartz/rpc/client.go", imp("backend/quartz/storage"), ""},
		{"internal/daemon/backend/quartz/client.go", imp("backend/stdiorpc"), ""},
		{"internal/daemon/backend/quartz/client.go", imp("backend/codex/native"), "backend/codex/native"},
		{"internal/daemon/backend/codex/client.go", imp("backend/quartz"), "backend/quartz"},
		{"internal/daemon/backend/shared/other.go", imp("backend/pi"), "backend/pi"},
		{"internal/daemon/backend/quartz/client.go", imp("execution"), "execution"},
		{"internal/daemon/backend/quartz/native/store.go", imp("catalog"), "catalog"},
		{"internal/daemon/backend/pi/client.go", imp("plugin/notify"), "plugin/notify"},
		{"internal/daemon/backend/pi/contract_test.go", imp("execution"), ""},
		{"internal/daemon/execution/c.go", "func f() { _, _ = s.binding.(interface{ Extra() }) }", "named driver"},
		{"internal/daemon/d.go", "func f() { _, _ = i.Driver.(interface{ Probe() }) }", "named driver"},
		{"internal/daemon/d.go", "func f() { switch i.Driver.(type) { case interface{ Probe() }: } }", "named driver"},
		{"internal/daemon/d.go", "func f() { _, _ = i.Driver.(interface{ interface{ Probe() } }) }", "named driver"},
		{"internal/daemon/catalog/scanner.go", "func f() { _, _ = d.(interface{ Probe() }) }", "named driver"},
		{"internal/daemon/d.go", "func f() { _, _ = i.Driver.(interface{ driver.DraftStore; driver.IdleProver }) }", ""},
		{"internal/daemon/d.go", "func f() { _, _ = s.(interface{ Provider[func()] }) }", ""},
		{"internal/daemon/backend/future/driver.go", `const name = "codex"`, ""},
		{"cmd/mogud/main.go", imp("backend"), ""},
		{"internal/daemon/toolview/defaults.go", imp("backend/tooldefs"), ""},
		{"internal/daemon/backendx/main.go", imp("backend/tooldefs/private"), "backend/tooldefs/private"},
		{".hidden/_other.go", imp("backend/future/driver"), "backend/future/driver"},
		{"internal/daemon/other_test.go", imp("backend/pi/session"), "backend/pi/session"},
		{"internal/other/native_assembly_test.go", imp("backend/pi"), "backend/pi"},
		{"internal/daemon/other.go", "import alias `" + daemonPath + "backend/codex`", "backend/codex"},
		{"internal/daemon/native_assembly_test.go", imp("backend/pi/session"), ""},
		{"internal/daemon/wire_assembly_test.go", imp("backend/codex"), ""},
		{"internal/daemon/native_assembly_test.go", imp("backend/pi/extra"), "backend/pi/extra"},
		{"internal/daemon/wire_assembly_test.go", imp("backend/future"), "backend/future"},
		{"internal/daemon/session/identity_test.go", imp("backend/pi"), "backend/pi"},
		{"cmd/mogud/testdata/native-wire.go", imp("backend/codex"), "backend/codex"},
		{"internal/tui/ui_test.go", `const name = "pi"`, ""},
		{"internal/tui/ui.go", "import alias `example.org/google/pi` // codex", ""},
		{"internal/tui/ui.go", `const text = "ping copying api gpt4 2pi"`, ""},
		{"tests/multi-backend/other.go", "const text = `foo_pi`", `"pi"`},
		{"cmd/mogud/testdata/other.go", `const text = "\x43ODEX_HOME"`, `"CODEX"`},
		{"internal/view/view.go", `const text = "openai-codex"`, `"openai"`},
		{"examples/demo.go", `const text = "目录.Pi"`, `"Pi"`},
		{".hidden/main.go", `const text = "使用GPT模型"`, `"GPT"`},
		{"ui.go", `var text = "Claude-3"`, `"Claude"`},
		{"ui.go", `var text = "anthropic/key"`, `"anthropic"`},
		{"ui.go", `var text = "Gemini"`, `"Gemini"`},
		{"ui.go", `var text = "OpenRouter"`, `"OpenRouter"`},
		{"ui.go", `var text = "deepseek"`, `"deepseek"`},
		{"ui.go", `var text = "mistral"`, `"mistral"`},
		{"ui.go", `var text = "google"`, `"google"`},
		{"ui.go", `var text = "antigravity"`, `"antigravity"`},
		{"ui.go", "var re = regexp.MustCompile(`\\bcodex\\b`)", `"codex"`},
		{"ui.go", "var re = regexp.MustCompile(`\\\\bcodex\\b|\\bping\\b`)", ""},
		{"ui.go", `func match(kind string) bool { return kind == "quartz" }`, `"quartz"`},
		{"ui.go", `const text = "factory index stub_test nested quartzite"`, ""},
	} {
		src := "//go:build other\n\npackage p\n" + tt.code
		root := fstest.MapFS{}
		for _, file := range []string{"pi.go", "codex.go", "quartz.go", "factory.go", "index.go", "stub_test.go", "sub/nested.go"} {
			root[backendDir+"/"+file] = &fstest.MapFile{Data: []byte("package backend")}
		}
		root[tt.path] = &fstest.MapFile{Data: []byte(src)}
		got := backendViolations(t, root)
		if tt.want == "" {
			if len(got) != 0 {
				t.Errorf("%s: %s: unexpected violations: %v", tt.path, tt.code, got)
			}
		} else if len(got) != 1 || !strings.Contains(got[0], tt.path+":4:") || !strings.Contains(got[0], tt.want) {
			t.Errorf("%s: %s: want violation mentioning %s on line 4, got %v", tt.path, tt.code, tt.want, got)
		}
	}
}
