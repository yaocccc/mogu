// Command gofocus classifies pairs of Go sources supplied on stdin.
package main

import (
	"encoding/json"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type focus struct {
	Names      []string `json:"names"`
	Concurrent bool     `json:"concurrent"`
}

type fallback struct {
	Reason string `json:"reason"`
}

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer) error {
	var changes map[string]struct{ Before, After string }
	if err := json.NewDecoder(in).Decode(&changes); err != nil {
		return err
	}
	results := make(map[string]any)
	for path, c := range changes {
		results[path] = classify(path, c.Before, c.After)
	}
	return json.NewEncoder(out).Encode(results)
}

type function struct {
	decl         *ast.FuncDecl
	prefix, body string
}

type source struct {
	file     *ast.File
	funcs    []function
	tail     string
	counts   map[string]int
	testing  bool
	syncPkgs map[string]bool
}

func parse(src string) (source, string) {
	var s source
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "", src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return s, "cannot parse Go source"
	}
	s.file = file
	if ast.IsGenerated(file) {
		return s, "generated file"
	}
	for _, group := range file.Comments {
		for _, c := range group.List {
			if constraint.IsGoBuild(c.Text) || constraint.IsPlusBuild(c.Text) {
				return s, "build constraint"
			}
		}
	}
	s.syncPkgs = make(map[string]bool)
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		switch path {
		case "testing":
			if imp.Name != nil || s.testing {
				return s, "nonstandard testing import"
			}
			s.testing = true
		case "sync", "sync/atomic":
			name := strings.TrimPrefix(path, "sync/")
			if imp.Name != nil {
				name = imp.Name.Name
			}
			if name == "." {
				return s, "dot-imported synchronization package"
			}
			s.syncPkgs[name] = true
		}
	}

	// Keep the braces and every intervening byte outside the editable spans.
	f := fs.File(file.Pos())
	start := 0
	s.counts = make(map[string]int)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		s.counts[fn.Name.Name]++
		if fn.Body != nil {
			left, right := f.Offset(fn.Body.Lbrace)+1, f.Offset(fn.Body.Rbrace)
			s.funcs = append(s.funcs, function{fn, src[start:left], src[left:right]})
			start = right
		}
	}
	s.tail = src[start:]
	return s, ""
}

func classify(path, before, after string) any {
	a, reason := parse(before)
	if reason != "" {
		return fallback{reason}
	}
	b, reason := parse(after)
	if reason != "" {
		return fallback{reason}
	}
	outside := fallback{"change outside function bodies"}
	if len(a.funcs) != len(b.funcs) || a.tail != b.tail {
		return outside
	}
	var result focus
	for i, old := range a.funcs {
		newFn := b.funcs[i]
		if old.prefix != newFn.prefix {
			return outside
		}
		if old.body == newFn.body {
			continue
		}
		name := old.decl.Name.Name
		if name == "init" || name == "TestMain" || name == "_" || a.counts[name] != 1 {
			return fallback{"special or ambiguous function: " + name}
		}
		if strings.HasSuffix(path, "_test.go") && old.decl.Recv != nil {
			return fallback{"method: " + name}
		}
		result.Names = append(result.Names, name)
		result.Concurrent = result.Concurrent || a.concurrent(old.decl.Body) || b.concurrent(newFn.decl.Body)
	}
	if len(result.Names) == 0 {
		return fallback{"no changed functions"}
	}
	if strings.HasSuffix(path, "_test.go") {
		result.Names = testUsers(filepath.Dir(path), result.Names)
		if len(result.Names) == 0 {
			return fallback{"cannot isolate test users"}
		}
	}
	sort.Strings(result.Names)
	return result
}

// A package-level function in a test file is visible only to tests in
// this directory. Follow all references (including callbacks and closures)
// without guessing types. An unsupported caller invalidates the entire slice.
func testUsers(dir string, changed []string) []string {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	users := map[string][]string{}
	tests := map[string]bool{}
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), "_test.go") {
			continue
		}
		if !file.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return nil
		}
		src, reason := parse(string(data))
		if src.file == nil {
			return nil
		}
		for _, decl := range src.file.Decls {
			// Visit unsupported declarations in full, including their name.
			// A reference from such a declaration has no usable caller.
			owner := ""
			node := ast.Node(decl)
			if f, ok := decl.(*ast.FuncDecl); ok && f.Recv == nil && f.Body != nil && reason == "" {
				name := f.Name.Name
				test := src.testing && ordinaryTest(f)
				_, duplicate := tests[name]
				if !duplicate && name != "TestMain" && (test || !entryPoint.MatchString(name)) {
					owner, node = name, f.Body
					tests[name] = test
				}
			}
			for n := range ast.Preorder(node) {
				if id, ok := n.(*ast.Ident); ok {
					users[id.Name] = append(users[id.Name], owner)
				}
			}
		}
	}
	var names []string
	seen := map[string]bool{}
	var visit func(string) bool
	visit = func(name string) bool {
		if ok, visited := seen[name]; visited {
			return ok
		}
		seen[name] = false // cycles are ambiguous
		test, defined := tests[name]
		if !defined || !test && len(users[name]) == 0 {
			return false
		}
		if test {
			names = append(names, name)
		}
		for _, caller := range users[name] {
			if !visit(caller) {
				return false
			}
		}
		seen[name] = true
		return true
	}
	for _, name := range changed {
		if !visit(name) {
			return nil
		}
	}
	return names
}

var entryPoint = regexp.MustCompile(`^(Test|Example|Benchmark|Fuzz|init$|_$)`)
var testName = regexp.MustCompile(`^Test[A-Z0-9_][A-Za-z0-9_]*$`)

func ordinaryTest(fn *ast.FuncDecl) bool {
	t := fn.Type
	if fn.Recv != nil || t.TypeParams != nil || t.Results != nil || t.Params.NumFields() != 1 || !testName.MatchString(fn.Name.Name) {
		return false
	}
	ptr, ok := t.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := ptr.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "T" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "testing"
}

func (s source) concurrent(body *ast.BlockStmt) bool {
	for n := range ast.Preorder(body) {
		switch x := n.(type) {
		case *ast.GoStmt, *ast.ChanType, *ast.SendStmt, *ast.SelectStmt:
			return true
		case *ast.UnaryExpr:
			if x.Op == token.ARROW {
				return true
			}
		case *ast.SelectorExpr:
			if pkg, ok := x.X.(*ast.Ident); ok && s.syncPkgs[pkg.Name] {
				return true
			}
		case *ast.CallExpr:
			switch fn := x.Fun.(type) {
			case *ast.Ident:
				if fn.Name == "close" || fn.Name == "spawn" {
					return true
				}
			case *ast.SelectorExpr:
				switch fn.Sel.Name {
				case "Go", "Spawn", "Parallel", "Lock", "Unlock", "RLock", "RUnlock", "TryLock", "TryRLock":
					return true
				}
			}
		}
	}
	return false
}
