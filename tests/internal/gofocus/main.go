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
		if strings.HasSuffix(path, "_test.go") && (!a.testing || !ordinaryTest(old.decl)) {
			return fallback{"not an ordinary test: " + name}
		}
		result.Names = append(result.Names, name)
		result.Concurrent = result.Concurrent || a.concurrent(old.decl.Body) || b.concurrent(newFn.decl.Body)
	}
	if len(result.Names) == 0 {
		return fallback{"no changed functions"}
	}
	sort.Strings(result.Names)
	return result
}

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
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GoStmt, *ast.ChanType, *ast.SendStmt, *ast.SelectStmt:
			found = true
		case *ast.UnaryExpr:
			found = found || x.Op == token.ARROW
		case *ast.Ident:
			switch x.Name {
			case "Go", "Spawn", "spawn", "Parallel", "Lock", "Unlock", "RLock", "RUnlock", "TryLock", "TryRLock",
				"Add", "Wait", "Done", "Signal", "Broadcast", "Do", "close",
				"Load", "Store", "Swap", "CompareAndSwap", "LoadOrStore", "LoadAndDelete":
				found = true
			default:
				found = found || s.syncPkgs[x.Name]
			}
		}
		return !found
	})
	return found
}
