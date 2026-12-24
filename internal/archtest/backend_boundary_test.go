package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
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
	"internal/daemon/native_assembly_test.go":           {"pi", "pi/activity", "pi/pirpc", "pi/runtime", "pi/session"},
	"internal/daemon/wire_assembly_test.go":             {"pi", "codex"},
	"internal/daemon/session/activity_assembly_test.go": {"pi/activity", "codex/activity"},
}

func isTestSource(path string) bool {
	switch path {
	case "cmd/mogud/testdata/native-wire.go", "tests/multi-backend/bench/main.go", "tests/multi-backend/rollback-probe.go":
		return true
	}
	return strings.HasSuffix(path, "_test.go")
}

const backendDir = "internal/daemon/backend"

// Both guards use backend/<kind>.go; TestFactoryFiles checks linked kinds.
func backendNames(t *testing.T, root fs.FS) *regexp.Regexp {
	t.Helper()
	files, err := fs.ReadDir(root, backendDir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"openai", "claude", "anthropic", "gemini", "openrouter", "deepseek", "mistral", "gpt", "google", "antigravity"}
	for _, file := range files {
		name := file.Name()
		kind, ok := strings.CutSuffix(name, ".go")
		if file.Type().IsRegular() && ok && name != "factory.go" && name != "index.go" && !strings.HasSuffix(name, "_test.go") {
			names = append(names, regexp.QuoteMeta(kind))
		}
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
	names := backendNames(t, root)
	var problems []string
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch path {
			case backendDir, ".worktrees", "web/dist", "web/.vite":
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
		problems = append(problems, backendFileViolations(t, path, src, names)...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return problems
}

func backendFileViolations(t *testing.T, path string, src []byte, names *regexp.Regexp) []string {
	t.Helper()
	mode := parser.SkipObjectResolution
	if isTestSource(path) {
		mode |= parser.ImportsOnly
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, mode)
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
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ImportSpec:
			imp := value(n.Path)
			sub, ok := strings.CutPrefix(imp, daemonPath+"backend/")
			if ok && sub != "tooldefs" && !slices.Contains(fixtureImports[path], sub) {
				problems = append(problems, fmt.Sprintf("%s: imports %q; use the neutral backend API or a test fixture assembly helper",
					fset.PositionFor(n.Path.Pos(), false), imp))
			}
			return false // import paths aren't production string literals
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
		{"internal/daemon/session/activity_assembly_test.go", imp("backend/codex/activity"), ""},
		{"internal/daemon/native_assembly_test.go", imp("backend/pi/extra"), "backend/pi/extra"},
		{"internal/daemon/wire_assembly_test.go", imp("backend/future"), "backend/future"},
		{"internal/daemon/session/activity_assembly_test.go", imp("backend/pi"), "backend/pi"},
		{"cmd/mogud/testdata/native-wire.go", imp("backend/codex"), "backend/codex"},
		{"tests/multi-backend/bench/main.go", `const name = "pi"`, ""},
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
		root := fstest.MapFS{
			"internal/daemon/backend/pi.go":         {},
			"internal/daemon/backend/codex.go":      {},
			"internal/daemon/backend/quartz.go":     {},
			"internal/daemon/backend/factory.go":    {},
			"internal/daemon/backend/index.go":      {},
			"internal/daemon/backend/stub_test.go":  {},
			"internal/daemon/backend/sub/nested.go": {},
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
