package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const daemonPath = module + "/internal/daemon/"

func neutralPackage(pkg string) bool {
	return covers(daemonPath+"execution", pkg) || covers(daemonPath+"driver", pkg) || covers(daemonPath+"catalog", pkg)
}

var neutralRule = rule{
	Deny:   []string{daemonPath + "backend", daemonPath + "session", module + "/internal/proto"},
	Reason: "shared drivers, execution and catalog are independent of native adapters, session projections and public wire types",
}

// Import edges cannot detect inline Pi commands. The native protocol builds
// envelopes around a raw string key "type". Keep construction of those maps
// out of neutral code; reading an object's type is not a write.
func writesWireType(n ast.Node) bool {
	isType := func(e ast.Expr) bool {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return false
		}
		key, err := strconv.Unquote(lit.Value)
		return err == nil && key == "type"
	}
	switch n := n.(type) {
	case *ast.KeyValueExpr:
		return isType(n.Key)
	case *ast.AssignStmt:
		for _, lhs := range n.Lhs {
			if ix, ok := lhs.(*ast.IndexExpr); ok && isType(ix.Index) {
				return true
			}
		}
	}
	return false
}

func TestMultiBackendNeutralWire(t *testing.T) {
	root := filepath.Join("..", "daemon")
	err := filepath.WalkDir(root, func(path string, ent fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ent.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil || !neutralPackage(daemonPath+filepath.ToSlash(rel)) {
			return err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if writesWireType(n) {
				t.Errorf("%s: construct native wire envelopes in the adapter", fset.Position(n.Pos()))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMultiBackendBoundaryGuard(t *testing.T) {
	for _, from := range []string{"driver", "execution", "catalog/scanner"} {
		root := daemonPath + from
		for _, imp := range []string{daemonPath + "backend/pi", daemonPath + "session", module + "/internal/proto"} {
			g := graph{root: {"wrapper"}, "wrapper": {imp}}
			if !neutralPackage(root) || len(violations(g, root, neutralRule)) != 1 {
				t.Errorf("guard missed %s importing %s via wrapper", root, imp)
			}
		}
	}
	for _, tt := range []struct {
		stmt string
		want bool
	}{
		{`c := map[string]any{"type": "get_state"}`, true},
		{`c["type"], c["message"] = op, text`, true},
		{`kind := c["type"]`, false},
		{`event := Event{Kind: TurnStarted}`, false},
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "fixture.go", "package p; func run() {"+tt.stmt+"}", 0)
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		ast.Inspect(f, func(n ast.Node) bool { found = found || writesWireType(n); return !found })
		if found != tt.want {
			t.Errorf("%s: wire construction = %v, want %v", tt.stmt, found, tt.want)
		}
	}
}
