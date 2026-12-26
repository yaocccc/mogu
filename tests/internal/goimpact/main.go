// Command goimpact performs stdlib-only Go AST impact analysis for incremental
// test selection: package import scanning, git declaration diffing, intra-package
// reverse reference focusing with RPC method dispatch splitting, exported-symbol
// reverse-dependency pruning, backend-bridge isolation, exact archtest triggering,
// and per-package concurrency detection.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

const (
	minTestsForProdFocus = 25
	maxFocusRatio        = 0.45
	maxMutableVarRefs    = 5
)

type Change struct {
	Status  string `json:"status"`
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
}

type Request struct {
	Changes             []Change            `json:"changes"`
	DiffBase            string              `json:"diff_base,omitempty"`
	GitRange            string              `json:"git_range,omitempty"`
	ExtraPkgs           []string            `json:"extra_pkgs,omitempty"`
	ExtraReasons        map[string][]string `json:"extra_reasons,omitempty"`
	RacePackagePrefixes []string            `json:"race_package_prefixes,omitempty"`
	RaceFilePatterns    []string            `json:"race_file_patterns,omitempty"`
	GOOS                string              `json:"goos,omitempty"`
	GOARCH              string              `json:"goarch,omitempty"`
}

type PkgPlan struct {
	Pkg         string   `json:"pkg"`
	Mode        string   `json:"mode"` // "focused" or "package"
	RunPattern  string   `json:"run_pattern,omitempty"`
	TestCount   int      `json:"test_count,omitempty"`
	TotalTests  int      `json:"total_tests,omitempty"`
	Race        bool     `json:"race"`
	RaceReasons []string `json:"race_reasons,omitempty"`
	Reasons     []string `json:"reasons"`
}

type ArchtestPlan struct {
	Needed     bool     `json:"needed"`
	RunPattern string   `json:"run_pattern,omitempty"`
	Reasons    []string `json:"reasons,omitempty"`
}

type Response struct {
	Full        bool         `json:"full"`
	FullReasons []string     `json:"full_reasons,omitempty"`
	Packages    []PkgPlan    `json:"packages"`
	Archtest    ArchtestPlan `json:"archtest"`
}

type pkgInfo struct {
	rel          string // e.g. "./internal/daemon"
	dir          string // relative without "./", e.g. "internal/daemon"
	impPath      string // module + "/" + dir
	pkgName      string
	prodFiles    []string
	testFiles    []string
	xtestFiles   []string
	prodImports  map[string]bool
	testImports  map[string]bool
	xtestImports map[string]bool
}

func (p *pkgInfo) hasTests() bool {
	return len(p.testFiles) > 0 || len(p.xtestFiles) > 0
}

type repoIndex struct {
	root        string
	module      string
	goos        string
	goarch      string
	byRel       map[string]*pkgInfo
	byImp       map[string]*pkgInfo
	prodRdeps   map[string][]string // impPath -> sorted rels
	testRdeps   map[string][]string // impPath -> sorted rels
	protoByName map[string]string   // "MethodFoo" -> "foo.bar"
	protoByVal  map[string]string   // "foo.bar" -> "MethodFoo"
	backends    []string            // discovered from internal/daemon/backend/<kind>.go
}

var genericInterfaceMethods = map[string]bool{
	"String":        true,
	"Error":         true,
	"Close":         true,
	"Read":          true,
	"Write":         true,
	"Init":          true,
	"Update":        true,
	"View":          true,
	"ServeHTTP":     true,
	"MarshalJSON":   true,
	"UnmarshalJSON": true,
	"Unwrap":        true,
	"Format":        true,
	"Scan":          true,
	"Value":         true,
}

var knownGOOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true,
	"hurd": true, "illumos": true, "ios": true, "js": true, "linux": true,
	"nacl": true, "netbsd": true, "openbsd": true, "plan9": true, "solaris": true,
	"wasip1": true, "windows": true, "zos": true,
}

var knownGOARCH = map[string]bool{
	"386": true, "amd64": true, "amd64p32": true, "arm": true, "arm64": true,
	"arm64be": true, "armbe": true, "loong64": true, "mips": true, "mips64": true,
	"mips64le": true, "mips64p32": true, "mips64p32le": true, "mipsle": true,
	"ppc": true, "ppc64": true, "ppc64le": true, "riscv": true, "riscv64": true,
	"s390": true, "s390x": true, "sparc": true, "sparc64": true, "wasm": true,
}

var unixGOOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true,
	"hurd": true, "illumos": true, "ios": true, "linux": true, "netbsd": true,
	"openbsd": true, "solaris": true,
}

func main() {
	rootFlag := flag.String("root", ".", "repository root")
	flag.Parse()

	root, err := filepath.Abs(*rootFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "goimpact: %v\n", err)
		os.Exit(2)
	}

	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "goimpact: read stdin: %v\n", err)
		os.Exit(2)
	}
	var req Request
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			fmt.Fprintf(os.Stderr, "goimpact: decode request: %v\n", err)
			os.Exit(2)
		}
	}
	if req.GOOS == "" {
		req.GOOS = runtime.GOOS
	}
	if req.GOARCH == "" {
		req.GOARCH = runtime.GOARCH
	}

	resp, err := analyze(root, req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "goimpact: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(resp); err != nil {
		fmt.Fprintf(os.Stderr, "goimpact: encode response: %v\n", err)
		os.Exit(1)
	}
}

func addUnique(dst *[]string, val string) {
	if val == "" {
		return
	}
	if !slices.Contains(*dst, val) {
		*dst = append(*dst, val)
	}
}

func readModulePath(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", fmt.Errorf("module directive not found in go.mod")
}

func filenameMatchesPlatform(name, goos, goarch string) bool {
	stem := strings.TrimSuffix(name, ".go")
	stem = strings.TrimSuffix(stem, "_test")
	parts := strings.Split(stem, "_")
	if len(parts) <= 1 {
		return true
	}
	last := parts[len(parts)-1]
	prev := parts[len(parts)-2]
	if len(parts) >= 3 && knownGOOS[prev] && knownGOARCH[last] {
		return prev == goos && last == goarch
	}
	if knownGOOS[last] {
		return last == goos
	}
	if knownGOARCH[last] {
		return last == goarch
	}
	return true
}

func evalBuildTags(src []byte, goos, goarch string) bool {
	lines := strings.Split(string(src), "\n")
	var goBuildExpr constraint.Expr
	var plusBuildExprs []constraint.Expr
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "package ") {
			break
		}
		if !strings.HasPrefix(line, "//") {
			continue
		}
		if constraint.IsGoBuild(line) {
			if expr, err := constraint.Parse(line); err == nil {
				goBuildExpr = expr
			}
		} else if constraint.IsPlusBuild(line) {
			if expr, err := constraint.Parse(line); err == nil {
				plusBuildExprs = append(plusBuildExprs, expr)
			}
		}
	}
	eval := func(tag string) bool {
		switch tag {
		case goos, goarch, "gc":
			return true
		case "unix":
			return unixGOOS[goos]
		case "cgo", "race", "ignore":
			return false
		}
		if strings.HasPrefix(tag, "go1.") {
			return true
		}
		return false
	}
	if goBuildExpr != nil {
		return goBuildExpr.Eval(eval)
	}
	for _, expr := range plusBuildExprs {
		if !expr.Eval(eval) {
			return false
		}
	}
	return true
}

func scanRepo(root, goos, goarch string) (*repoIndex, error) {
	mod, err := readModulePath(root)
	if err != nil {
		return nil, err
	}
	idx := &repoIndex{
		root:        root,
		module:      mod,
		goos:        goos,
		goarch:      goarch,
		byRel:       make(map[string]*pkgInfo),
		byImp:       make(map[string]*pkgInfo),
		prodRdeps:   make(map[string][]string),
		testRdeps:   make(map[string][]string),
		protoByName: make(map[string]string),
		protoByVal:  make(map[string]string),
	}

	var dirs []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel != "." {
			base := d.Name()
			if base == ".git" || base == "node_modules" || base == "testdata" || base == "vendor" ||
				base == ".worktrees" || strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") {
				return filepath.SkipDir
			}
			if rel == "web" || rel == "docs" || rel == "bin" {
				return filepath.SkipDir
			}
		}
		entries, derr := os.ReadDir(path)
		if derr != nil {
			return nil
		}
		for _, ent := range entries {
			if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".go") {
				dirs = append(dirs, rel)
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}
	if workers > len(dirs) && len(dirs) > 0 {
		workers = len(dirs)
	}
	ch := make(chan string, len(dirs))
	for _, d := range dirs {
		ch <- d
	}
	close(ch)

	var mu sync.Mutex
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fset := token.NewFileSet()
			for dir := range ch {
				p := scanPackageDir(root, mod, dir, goos, goarch, fset)
				if p == nil {
					continue
				}
				mu.Lock()
				idx.byRel[p.rel] = p
				idx.byImp[p.impPath] = p
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	// Build separate prod and test reverse dependency adjacency maps.
	prodSets := make(map[string]map[string]bool)
	testSets := make(map[string]map[string]bool)
	for rel, p := range idx.byRel {
		for imp := range p.prodImports {
			if imp == mod || strings.HasPrefix(imp, mod+"/") {
				if prodSets[imp] == nil {
					prodSets[imp] = make(map[string]bool)
				}
				prodSets[imp][rel] = true
			}
		}
		for imp := range p.testImports {
			if imp == mod || strings.HasPrefix(imp, mod+"/") {
				if testSets[imp] == nil {
					testSets[imp] = make(map[string]bool)
				}
				testSets[imp][rel] = true
			}
		}
		for imp := range p.xtestImports {
			if imp == mod || strings.HasPrefix(imp, mod+"/") {
				if testSets[imp] == nil {
					testSets[imp] = make(map[string]bool)
				}
				testSets[imp][rel] = true
			}
		}
	}
	for imp, set := range prodSets {
		list := make([]string, 0, len(set))
		for r := range set {
			list = append(list, r)
		}
		sort.Strings(list)
		idx.prodRdeps[imp] = list
	}
	for imp, set := range testSets {
		list := make([]string, 0, len(set))
		for r := range set {
			list = append(list, r)
		}
		sort.Strings(list)
		idx.testRdeps[imp] = list
	}

	idx.backends = discoverBackendKinds(root)
	idx.loadProtoMethods()
	return idx, nil
}

func scanPackageDir(root, mod, dir, goos, goarch string, fset *token.FileSet) *pkgInfo {
	absDir := root
	rel := "."
	impPath := mod
	if dir != "." {
		absDir = filepath.Join(root, filepath.FromSlash(dir))
		rel = "./" + dir
		impPath = mod + "/" + dir
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil
	}
	p := &pkgInfo{
		rel:          rel,
		dir:          dir,
		impPath:      impPath,
		prodImports:  make(map[string]bool),
		testImports:  make(map[string]bool),
		xtestImports: make(map[string]bool),
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		if !filenameMatchesPlatform(name, goos, goarch) {
			continue
		}
		full := filepath.Join(absDir, name)
		src, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if !evalBuildTags(src, goos, goarch) {
			continue
		}
		file, err := parser.ParseFile(fset, full, src, parser.ImportsOnly|parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		relPath := name
		if dir != "." {
			relPath = dir + "/" + name
		}
		isTest := strings.HasSuffix(name, "_test.go")
		if isTest {
			if strings.HasSuffix(file.Name.Name, "_test") {
				p.xtestFiles = append(p.xtestFiles, relPath)
				for _, spec := range file.Imports {
					if imp, err := strconv.Unquote(spec.Path.Value); err == nil {
						p.xtestImports[imp] = true
					}
				}
			} else {
				if p.pkgName == "" {
					p.pkgName = file.Name.Name
				}
				p.testFiles = append(p.testFiles, relPath)
				for _, spec := range file.Imports {
					if imp, err := strconv.Unquote(spec.Path.Value); err == nil {
						p.testImports[imp] = true
					}
				}
			}
		} else {
			if p.pkgName == "" {
				p.pkgName = file.Name.Name
			}
			p.prodFiles = append(p.prodFiles, relPath)
			for _, spec := range file.Imports {
				if imp, err := strconv.Unquote(spec.Path.Value); err == nil {
					p.prodImports[imp] = true
				}
			}
		}
	}
	if len(p.prodFiles) == 0 && len(p.testFiles) == 0 && len(p.xtestFiles) == 0 {
		return nil
	}
	sort.Strings(p.prodFiles)
	sort.Strings(p.testFiles)
	sort.Strings(p.xtestFiles)
	return p
}

// discoverBackendKinds matches internal/archtest/backend_boundary_test.go:
// every regular top-level <kind>.go inside internal/daemon/backend/ except
// factory.go, index.go, and *_test.go declares a backend kind.
func discoverBackendKinds(root string) []string {
	entries, err := os.ReadDir(filepath.Join(root, "internal", "daemon", "backend"))
	if err != nil {
		return nil
	}
	var kinds []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		kind, ok := strings.CutSuffix(name, ".go")
		if ok && name != "factory.go" && name != "index.go" && !strings.HasSuffix(name, "_test.go") {
			kinds = append(kinds, kind)
		}
	}
	sort.Strings(kinds)
	return kinds
}

// loadProtoMethods extracts Method* string constants from internal/proto so
// RPC method dispatch switches can link handlers to wire tests referencing
// either proto.MethodX or its wire string literal.
func (idx *repoIndex) loadProtoMethods() {
	p := idx.byRel["./internal/proto"]
	if p == nil {
		return
	}
	fset := token.NewFileSet()
	for _, relPath := range p.prodFiles {
		file, err := parser.ParseFile(fset, filepath.Join(idx.root, filepath.FromSlash(relPath)), nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, ident := range vs.Names {
					if !strings.HasPrefix(ident.Name, "Method") || i >= len(vs.Values) {
						continue
					}
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					if val, err := strconv.Unquote(lit.Value); err == nil && val != "" {
						idx.protoByName[ident.Name] = val
						idx.protoByVal[val] = ident.Name
					}
				}
			}
		}
	}
}

// --- Diffing and Declaration Extraction ---

type fileDiff struct {
	path               string
	pkgRel             string
	status             string
	isTest             bool
	isXTest            bool
	haveOld            bool
	semanticNoOp       bool
	importsChanged     bool
	blankImportChanged bool
	directivesChanged  bool
	embedChanged       bool
	initChanged        bool
	testMainChanged    bool
	fallbackWholePkg   bool
	changedDeclKeys    map[string]bool // e.g. "func:Foo", "method:Server.Bar", "type:Cfg", "val:Default"
	changedWireMethods map[string]bool // e.g. "MethodWorktreesList"
	allNewDeclKeys     map[string]bool
	newAST             *ast.File
	oldAST             *ast.File
}

type gitRefs struct {
	oldRef   string
	newRef   string // empty means read from working tree
	hasGit   bool
	rootPath string
}

func resolveGitRefs(root string, req Request) gitRefs {
	refs := gitRefs{rootPath: root}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return refs
	}
	refs.hasGit = true
	if req.GitRange != "" {
		if a, b, ok := strings.Cut(req.GitRange, "..."); ok {
			out, err := runGit(root, "merge-base", a, b)
			if err == nil && strings.TrimSpace(out) != "" {
				refs.oldRef = strings.TrimSpace(out)
			} else {
				refs.oldRef = a
			}
			if b != "" && b != "HEAD" {
				refs.newRef = b
			}
			return refs
		}
		if a, b, ok := strings.Cut(req.GitRange, ".."); ok {
			refs.oldRef = a
			if b != "" && b != "HEAD" {
				refs.newRef = b
			}
			return refs
		}
	}
	if req.DiffBase != "" {
		refs.oldRef = req.DiffBase
	} else {
		refs.oldRef = "HEAD"
	}
	return refs
}

func runGit(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	return string(out), err
}

func (g gitRefs) readOld(path string) ([]byte, bool) {
	if !g.hasGit || g.oldRef == "" {
		return nil, false
	}
	cmd := exec.Command("git", "show", g.oldRef+":"+path)
	cmd.Dir = g.rootPath
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	return out, true
}

func (g gitRefs) readNew(path string) ([]byte, bool) {
	if g.newRef != "" && g.hasGit {
		cmd := exec.Command("git", "show", g.newRef+":"+path)
		cmd.Dir = g.rootPath
		out, err := cmd.Output()
		if err != nil {
			return nil, false
		}
		return out, true
	}
	out, err := os.ReadFile(filepath.Join(g.rootPath, filepath.FromSlash(path)))
	if err != nil {
		return nil, false
	}
	return out, true
}

func extractDirectives(src []byte) (buildDirs []string, embedDirs []string) {
	for _, raw := range strings.Split(string(src), "\n") {
		line := strings.TrimSpace(raw)
		if constraint.IsGoBuild(line) || constraint.IsPlusBuild(line) {
			buildDirs = append(buildDirs, line)
		} else if strings.HasPrefix(line, "//go:embed") {
			embedDirs = append(embedDirs, line)
		}
	}
	sort.Strings(buildDirs)
	sort.Strings(embedDirs)
	return buildDirs, embedDirs
}

func printNode(fset *token.FileSet, n any) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, fset, n)
	return buf.String()
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.IndexExpr:
		return receiverTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	}
	return ""
}

func declKeyForFunc(fn *ast.FuncDecl, initIdx *int) string {
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		recv := receiverTypeName(fn.Recv.List[0].Type)
		if recv != "" {
			return "method:" + recv + "." + fn.Name.Name
		}
	}
	if fn.Name.Name == "init" {
		*initIdx++
		return fmt.Sprintf("init:%d", *initIdx)
	}
	return "func:" + fn.Name.Name
}

func isCompileTimeIfaceCheck(vs *ast.ValueSpec) bool {
	if vs.Type == nil || len(vs.Names) != 1 || vs.Names[0].Name != "_" || len(vs.Values) != 1 {
		return false
	}
	switch v := vs.Values[0].(type) {
	case *ast.CallExpr:
		if len(v.Args) == 1 {
			if id, ok := v.Args[0].(*ast.Ident); ok && id.Name == "nil" {
				return true
			}
		}
	case *ast.CompositeLit:
		return len(v.Elts) == 0
	}
	return false
}

func hasIota(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(cur ast.Node) bool {
		if found {
			return false
		}
		if id, ok := cur.(*ast.Ident); ok && id.Name == "iota" {
			found = true
			return false
		}
		return true
	})
	return found
}

type parsedFileDecls struct {
	imports      map[string]bool // "alias:path"
	blankImports map[string]bool // "path"
	decls        map[string]string
	funcNodes    map[string]*ast.FuncDecl
	iotaBlocks   map[string][]string // declKey -> sibling declKeys in same iota const block
}

func extractFileDecls(fset *token.FileSet, file *ast.File) parsedFileDecls {
	out := parsedFileDecls{
		imports:      make(map[string]bool),
		blankImports: make(map[string]bool),
		decls:        make(map[string]string),
		funcNodes:    make(map[string]*ast.FuncDecl),
		iotaBlocks:   make(map[string][]string),
	}
	initIdx := 0
	blankIdx := 0
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			key := declKeyForFunc(d, &initIdx)
			out.decls[key] = printNode(fset, d)
			out.funcNodes[key] = d
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				for _, spec := range d.Specs {
					is, ok := spec.(*ast.ImportSpec)
					if !ok {
						continue
					}
					imp, _ := strconv.Unquote(is.Path.Value)
					alias := ""
					if is.Name != nil {
						alias = is.Name.Name
					}
					out.imports[alias+":"+imp] = true
					if alias == "_" {
						out.blankImports[imp] = true
					}
				}
				continue
			}
			isIotaBlock := d.Tok == token.CONST && hasIota(d)
			var blockKeys []string
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					key := "type:" + s.Name.Name
					out.decls[key] = printNode(fset, s)
				case *ast.ValueSpec:
					printed := printNode(fset, s)
					for _, name := range s.Names {
						if name.Name == "_" {
							if isCompileTimeIfaceCheck(s) {
								continue
							}
							blankIdx++
							key := fmt.Sprintf("blank:%d", blankIdx)
							out.decls[key] = printed
							continue
						}
						key := "val:" + name.Name
						out.decls[key] = printed
						if isIotaBlock {
							blockKeys = append(blockKeys, key)
						}
					}
				}
			}
			if isIotaBlock && len(blockKeys) > 1 {
				for _, k := range blockKeys {
					out.iotaBlocks[k] = blockKeys
				}
			}
		}
	}
	return out
}

func mapsEqual(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// protoAliasInFile returns the local import alias for <module>/internal/proto, or "".
func protoAliasInFile(file *ast.File, mod string) string {
	if file == nil {
		return ""
	}
	target := mod + "/internal/proto"
	for _, spec := range file.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil || imp != target {
			continue
		}
		if spec.Name != nil {
			return spec.Name.Name
		}
		return "proto"
	}
	return ""
}

func extractCaseProtoMethods(list []ast.Expr, protoAlias string, protoByName, protoByVal map[string]string) []string {
	var methods []string
	for _, expr := range list {
		if m := exprProtoMethod(expr, protoAlias, protoByName, protoByVal); m != "" {
			addUnique(&methods, m)
		}
	}
	return methods
}

func exprProtoMethod(expr ast.Expr, protoAlias string, protoByName, protoByVal map[string]string) string {
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok && id.Name == protoAlias && protoByName[e.Sel.Name] != "" {
			return e.Sel.Name
		}
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			if val, err := strconv.Unquote(e.Value); err == nil {
				if name := protoByVal[val]; name != "" {
					return name
				}
			}
		}
	}
	return ""
}

func isMethodDispatchSwitch(sw *ast.SwitchStmt, protoAlias string, protoByName, protoByVal map[string]string) bool {
	if sw.Body == nil {
		return false
	}
	methodArms := 0
	for _, stmt := range sw.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok || len(cc.List) == 0 {
			continue
		}
		if len(extractCaseProtoMethods(cc.List, protoAlias, protoByName, protoByVal)) > 0 {
			methodArms++
		}
	}
	if methodArms >= 2 {
		return true
	}
	if methodArms == 1 {
		if sel, ok := sw.Tag.(*ast.SelectorExpr); ok && sel.Sel.Name == "Method" {
			return true
		}
	}
	return false
}

// diffMethodDispatchFunc checks if the ONLY difference between oldFn and newFn
// lies inside specific proto.Method* case arms of a method-dispatch switch.
// If so, returns the affected proto.Method* names and ok=true.
func diffMethodDispatchFunc(
	oldFset *token.FileSet, oldFn *ast.FuncDecl, oldAlias string,
	newFset *token.FileSet, newFn *ast.FuncDecl, newAlias string,
	protoByName, protoByVal map[string]string,
) ([]string, bool) {
	if oldFn == nil || newFn == nil || oldFn.Body == nil || newFn.Body == nil {
		return nil, false
	}
	if printNode(oldFset, oldFn.Type) != printNode(newFset, newFn.Type) {
		return nil, false
	}
	if len(oldFn.Body.List) != len(newFn.Body.List) {
		return nil, false
	}
	var changedMethods []string
	matchedSwitch := false
	for i := range oldFn.Body.List {
		os1 := oldFn.Body.List[i]
		ns1 := newFn.Body.List[i]
		if printNode(oldFset, os1) == printNode(newFset, ns1) {
			continue
		}
		osw, ok1 := os1.(*ast.SwitchStmt)
		nsw, ok2 := ns1.(*ast.SwitchStmt)
		if !ok1 || !ok2 ||
			!isMethodDispatchSwitch(osw, oldAlias, protoByName, protoByVal) ||
			!isMethodDispatchSwitch(nsw, newAlias, protoByName, protoByVal) {
			return nil, false
		}
		if printNode(oldFset, osw.Init) != printNode(newFset, nsw.Init) ||
			printNode(oldFset, osw.Tag) != printNode(newFset, nsw.Tag) {
			return nil, false
		}
		oldArms := map[string]string{}
		newArms := map[string]string{}
		oldDefault := ""
		newDefault := ""
		for _, st := range osw.Body.List {
			cc, ok := st.(*ast.CaseClause)
			if !ok {
				return nil, false
			}
			ms := extractCaseProtoMethods(cc.List, oldAlias, protoByName, protoByVal)
			bodyStr := printNode(oldFset, cc)
			if len(ms) == 0 {
				oldDefault += bodyStr
			} else {
				for _, m := range ms {
					oldArms[m] = bodyStr
				}
			}
		}
		for _, st := range nsw.Body.List {
			cc, ok := st.(*ast.CaseClause)
			if !ok {
				return nil, false
			}
			ms := extractCaseProtoMethods(cc.List, newAlias, protoByName, protoByVal)
			bodyStr := printNode(newFset, cc)
			if len(ms) == 0 {
				newDefault += bodyStr
			} else {
				for _, m := range ms {
					newArms[m] = bodyStr
				}
			}
		}
		if oldDefault != newDefault {
			return nil, false
		}
		for m, s := range newArms {
			if oldArms[m] != s {
				addUnique(&changedMethods, m)
			}
		}
		for m := range oldArms {
			if _, ok := newArms[m]; !ok {
				addUnique(&changedMethods, m)
			}
		}
		matchedSwitch = true
	}
	return changedMethods, matchedSwitch && len(changedMethods) > 0
}

func analyzeFileDiff(idx *repoIndex, refs gitRefs, ch Change, pkgRel string) *fileDiff {
	path := ch.Path
	fd := &fileDiff{
		path:               path,
		pkgRel:             pkgRel,
		status:             ch.Status,
		isTest:             strings.HasSuffix(path, "_test.go"),
		changedDeclKeys:    make(map[string]bool),
		changedWireMethods: make(map[string]bool),
		allNewDeclKeys:     make(map[string]bool),
	}

	oldPath := path
	if ch.Status == "R" && ch.OldPath != "" {
		oldPath = ch.OldPath
	}

	var oldSrc, newSrc []byte
	var haveOld, haveNew bool
	if ch.Status != "A" {
		oldSrc, haveOld = refs.readOld(oldPath)
	}
	if ch.Status != "D" {
		newSrc, haveNew = refs.readNew(path)
	}
	fd.haveOld = haveOld

	oldFset := token.NewFileSet()
	newFset := token.NewFileSet()
	var oldDecls, newDecls parsedFileDecls
	var oldOK, newOK bool

	if haveOld {
		if f, err := parser.ParseFile(oldFset, oldPath, oldSrc, parser.SkipObjectResolution); err == nil {
			fd.oldAST = f
			oldDecls = extractFileDecls(oldFset, f)
			oldOK = true
		}
	}
	if haveNew {
		if f, err := parser.ParseFile(newFset, path, newSrc, parser.SkipObjectResolution); err == nil {
			fd.newAST = f
			fd.isXTest = fd.isTest && strings.HasSuffix(f.Name.Name, "_test")
			newDecls = extractFileDecls(newFset, f)
			for k := range newDecls.decls {
				fd.allNewDeclKeys[k] = true
			}
			newOK = true
		}
	}

	oldBuild, oldEmbed := extractDirectives(oldSrc)
	newBuild, newEmbed := extractDirectives(newSrc)
	fd.directivesChanged = !slices.Equal(oldBuild, newBuild)
	fd.embedChanged = !slices.Equal(oldEmbed, newEmbed)
	if fd.directivesChanged || fd.embedChanged {
		fd.fallbackWholePkg = true
	}

	if ch.Status == "D" {
		fd.importsChanged = true
		if oldOK {
			for k := range oldDecls.decls {
				fd.changedDeclKeys[k] = true
				if strings.HasPrefix(k, "init:") {
					fd.initChanged = true
				}
				if k == "func:TestMain" {
					fd.testMainChanged = true
				}
			}
		}
		fd.fallbackWholePkg = true
		return fd
	}

	if !newOK {
		fd.importsChanged = true
		fd.fallbackWholePkg = true
		return fd
	}

	if ch.Status == "A" || !oldOK {
		fd.importsChanged = true
		for k := range newDecls.decls {
			fd.changedDeclKeys[k] = true
			if strings.HasPrefix(k, "init:") {
				fd.initChanged = true
			}
			if k == "func:TestMain" {
				fd.testMainChanged = true
			}
		}
		if len(newDecls.decls) == 0 {
			fd.fallbackWholePkg = true
		}
		return fd
	}

	// Both old and new parsed cleanly.
	fd.importsChanged = !mapsEqual(oldDecls.imports, newDecls.imports)
	fd.blankImportChanged = !mapsEqual(oldDecls.blankImports, newDecls.blankImports)
	if fd.blankImportChanged {
		fd.fallbackWholePkg = true
	}

	// Synthetic unchanged "M" (e.g. unit tests invoking build_plan with status "M"
	// without modifying the file on disk): stay conservative instead of treating as no-op.
	if bytes.Equal(oldSrc, newSrc) && ch.Status == "M" {
		for k := range newDecls.decls {
			fd.changedDeclKeys[k] = true
		}
		if len(newDecls.decls) == 0 {
			fd.fallbackWholePkg = true
		}
		return fd
	}

	oldProtoAlias := protoAliasInFile(fd.oldAST, idx.module)
	newProtoAlias := protoAliasInFile(fd.newAST, idx.module)

	allKeys := make(map[string]bool)
	for k := range oldDecls.decls {
		allKeys[k] = true
	}
	for k := range newDecls.decls {
		allKeys[k] = true
	}
	for k := range allKeys {
		ov, inOld := oldDecls.decls[k]
		nv, inNew := newDecls.decls[k]
		if inOld && inNew && ov == nv {
			continue
		}
		if inOld && inNew && !fd.isTest {
			if ofn, ok1 := oldDecls.funcNodes[k]; ok1 {
				if nfn, ok2 := newDecls.funcNodes[k]; ok2 {
					if methods, split := diffMethodDispatchFunc(
						oldFset, ofn, oldProtoAlias,
						newFset, nfn, newProtoAlias,
						idx.protoByName, idx.protoByVal,
					); split {
						for _, m := range methods {
							fd.changedWireMethods[m] = true
						}
						continue
					}
				}
			}
		}
		fd.changedDeclKeys[k] = true
		for _, sib := range newDecls.iotaBlocks[k] {
			fd.changedDeclKeys[sib] = true
		}
		for _, sib := range oldDecls.iotaBlocks[k] {
			fd.changedDeclKeys[sib] = true
		}
		if strings.HasPrefix(k, "init:") {
			fd.initChanged = true
		}
		if k == "func:TestMain" {
			fd.testMainChanged = true
		}
		if strings.HasPrefix(k, "blank:") {
			fd.fallbackWholePkg = true
		}
	}

	if len(fd.changedDeclKeys) == 0 && len(fd.changedWireMethods) == 0 &&
		!fd.importsChanged && !fd.directivesChanged && !fd.embedChanged && ch.Status == "M" {
		fd.semanticNoOp = true
	}
	return fd
}

// --- Intra-Package Reference Graph ---

type scopeKind int

const (
	scopeProd scopeKind = iota
	scopeTest
	scopeXTest
)

type declNode struct {
	id            string // e.g. "prod:func:Foo", "test:func:TestFoo", "xtest:func:TestBar", "wire:MethodX"
	key           string // "func:Foo", "method:T.M", "type:T", "val:V"
	name          string // short name ("Foo", "M", "T", "V")
	recvType      string // for methods
	file          string // repo-relative path
	scope         scopeKind
	isTopTest     bool
	isExported    bool
	isMethod      bool
	isType        bool
	isMutableVar  bool
	usesReflect   bool
	usesConcur    bool
	node          ast.Node
	importAliases map[string]string // alias -> importPath
}

type pkgGraph struct {
	pkg        *pkgInfo
	nodes      map[string]*declNode
	byScopeKey map[scopeKind]map[string]*declNode
	// Name lookup indexes per scope
	byName        map[scopeKind]map[string][]*declNode
	methodsByType map[scopeKind]map[string]map[string]*declNode
	methodsByName map[scopeKind]map[string][]*declNode
	funcReturns   map[scopeKind]map[string][]string            // funcName -> return base type names
	methodReturns map[scopeKind]map[string]map[string][]string // recvType -> methodName -> return base type names
	ifaceMethods  map[string][]*declNode                       // methodName -> interface declNodes in prod
	embeds        map[string][]string                          // structType -> embedded type names (prod)
	revAdj        map[string]map[string]bool
	totalTests    int
	allTestNames  []string
	parsedFiles   map[string]*ast.File
}

func isTopLevelTestFunc(fn *ast.FuncDecl) bool {
	if fn.Recv != nil {
		return false
	}
	name := fn.Name.Name
	if name == "TestMain" {
		return false
	}
	return strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example")
}

func astNodeUsesConcurrency(n ast.Node, aliases map[string]string) bool {
	if n == nil {
		return false
	}
	syncAlias := ""
	atomicAlias := ""
	for alias, imp := range aliases {
		if imp == "sync" {
			syncAlias = alias
		} else if imp == "sync/atomic" {
			atomicAlias = alias
		}
	}
	found := false
	ast.Inspect(n, func(cur ast.Node) bool {
		if found || cur == nil {
			return false
		}
		switch x := cur.(type) {
		case *ast.GoStmt, *ast.ChanType, *ast.SendStmt:
			found = true
			return false
		case *ast.UnaryExpr:
			if x.Op == token.ARROW {
				found = true
				return false
			}
		case *ast.SelectorExpr:
			sel := x.Sel.Name
			if id, ok := x.X.(*ast.Ident); ok {
				if syncAlias != "" && id.Name == syncAlias {
					switch sel {
					case "Mutex", "RWMutex", "WaitGroup", "Cond", "Once", "Map", "Pool":
						found = true
						return false
					}
				}
				if atomicAlias != "" && id.Name == atomicAlias {
					found = true
					return false
				}
			}
			switch sel {
			case "Lock", "RLock", "Unlock", "RUnlock":
				found = true
				return false
			case "Go":
				if inner, ok := x.X.(*ast.SelectorExpr); ok && (inner.Sel.Name == "wg" || inner.Sel.Name == "ops") {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func astNodeUsesReflect(n ast.Node, aliases map[string]string) bool {
	reflectAlias := ""
	for alias, imp := range aliases {
		if imp == "reflect" {
			reflectAlias = alias
			break
		}
	}
	if reflectAlias == "" || n == nil {
		return false
	}
	found := false
	ast.Inspect(n, func(cur ast.Node) bool {
		if found {
			return false
		}
		if sel, ok := cur.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == reflectAlias {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func importAliasesForFile(file *ast.File, idx *repoIndex) map[string]string {
	aliases := make(map[string]string, len(file.Imports))
	for _, spec := range file.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		alias := ""
		if spec.Name != nil {
			alias = spec.Name.Name
		} else if p := idx.byImp[imp]; p != nil && p.pkgName != "" {
			alias = p.pkgName
		} else {
			parts := strings.Split(imp, "/")
			alias = parts[len(parts)-1]
		}
		if alias != "" && alias != "_" && alias != "." {
			aliases[alias] = imp
		}
	}
	return aliases
}

func buildPkgGraph(idx *repoIndex, p *pkgInfo) *pkgGraph {
	g := &pkgGraph{
		pkg:           p,
		nodes:         make(map[string]*declNode),
		byScopeKey:    map[scopeKind]map[string]*declNode{scopeProd: {}, scopeTest: {}, scopeXTest: {}},
		byName:        map[scopeKind]map[string][]*declNode{scopeProd: {}, scopeTest: {}, scopeXTest: {}},
		methodsByType: map[scopeKind]map[string]map[string]*declNode{scopeProd: {}, scopeTest: {}, scopeXTest: {}},
		methodsByName: map[scopeKind]map[string][]*declNode{scopeProd: {}, scopeTest: {}, scopeXTest: {}},
		funcReturns:   map[scopeKind]map[string][]string{scopeProd: {}, scopeTest: {}, scopeXTest: {}},
		methodReturns: map[scopeKind]map[string]map[string][]string{scopeProd: {}, scopeTest: {}, scopeXTest: {}},
		ifaceMethods:  make(map[string][]*declNode),
		embeds:        make(map[string][]string),
		revAdj:        make(map[string]map[string]bool),
		parsedFiles:   make(map[string]*ast.File),
	}

	addEdge := func(from, to string) {
		if from == "" || to == "" || from == to {
			return
		}
		if g.revAdj[to] == nil {
			g.revAdj[to] = make(map[string]bool)
		}
		g.revAdj[to][from] = true
	}

	ensureWireNode := func(methodName string) *declNode {
		id := "wire:" + methodName
		if n, ok := g.nodes[id]; ok {
			return n
		}
		n := &declNode{id: id, key: id, name: methodName, scope: scopeProd}
		g.nodes[id] = n
		return n
	}

	type fileEntry struct {
		rel   string
		scope scopeKind
		file  *ast.File
	}
	type parseJob struct {
		rel   string
		scope scopeKind
	}
	jobs := make([]parseJob, 0, len(p.prodFiles)+len(p.testFiles)+len(p.xtestFiles))
	for _, relPath := range p.prodFiles {
		jobs = append(jobs, parseJob{rel: relPath, scope: scopeProd})
	}
	for _, relPath := range p.testFiles {
		jobs = append(jobs, parseJob{rel: relPath, scope: scopeTest})
	}
	for _, relPath := range p.xtestFiles {
		jobs = append(jobs, parseJob{rel: relPath, scope: scopeXTest})
	}
	results := make([]fileEntry, len(jobs))
	if len(jobs) <= 8 {
		fset := token.NewFileSet()
		for i, job := range jobs {
			full := filepath.Join(idx.root, filepath.FromSlash(job.rel))
			if file, err := parser.ParseFile(fset, full, nil, parser.SkipObjectResolution); err == nil {
				results[i] = fileEntry{rel: job.rel, scope: job.scope, file: file}
			}
		}
	} else {
		workers := runtime.NumCPU()
		if workers < 2 {
			workers = 2
		}
		if workers > len(jobs) {
			workers = len(jobs)
		}
		jch := make(chan int, len(jobs))
		for i := range jobs {
			jch <- i
		}
		close(jch)
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				fset := token.NewFileSet()
				for i := range jch {
					job := jobs[i]
					full := filepath.Join(idx.root, filepath.FromSlash(job.rel))
					if file, err := parser.ParseFile(fset, full, nil, parser.SkipObjectResolution); err == nil {
						results[i] = fileEntry{rel: job.rel, scope: job.scope, file: file}
					}
				}
			}()
		}
		wg.Wait()
	}
	allFiles := make([]fileEntry, 0, len(jobs))
	for _, fe := range results {
		if fe.file != nil {
			g.parsedFiles[fe.rel] = fe.file
			allFiles = append(allFiles, fe)
		}
	}

	scopePrefix := func(sc scopeKind) string {
		switch sc {
		case scopeProd:
			return "prod:"
		case scopeTest:
			return "test:"
		default:
			return "xtest:"
		}
	}

	// Pass 1: register all top-level declarations.
	for _, fe := range allFiles {
		aliases := importAliasesForFile(fe.file, idx)
		initIdx := 0
		for _, decl := range fe.file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				key := declKeyForFunc(d, &initIdx)
				id := scopePrefix(fe.scope) + key
				recv := ""
				if d.Recv != nil && len(d.Recv.List) > 0 {
					recv = receiverTypeName(d.Recv.List[0].Type)
				}
				dn := &declNode{
					id:            id,
					key:           key,
					name:          d.Name.Name,
					recvType:      recv,
					file:          fe.rel,
					scope:         fe.scope,
					isTopTest:     fe.scope != scopeProd && isTopLevelTestFunc(d),
					isMethod:      recv != "",
					isExported:    fe.scope == scopeProd && ast.IsExported(d.Name.Name) && (recv == "" || ast.IsExported(recv)),
					usesReflect:   astNodeUsesReflect(d, aliases),
					usesConcur:    astNodeUsesConcurrency(d, aliases),
					node:          d,
					importAliases: aliases,
				}
				g.nodes[id] = dn
				g.byScopeKey[fe.scope][key] = dn
				if dn.isTopTest {
					g.totalTests++
					g.allTestNames = append(g.allTestNames, dn.name)
				}
				if recv != "" {
					if g.methodsByType[fe.scope][recv] == nil {
						g.methodsByType[fe.scope][recv] = make(map[string]*declNode)
					}
					g.methodsByType[fe.scope][recv][dn.name] = dn
					g.methodsByName[fe.scope][dn.name] = append(g.methodsByName[fe.scope][dn.name], dn)
					if rets := extractReturnTypes(d); len(rets) > 0 {
						if g.methodReturns[fe.scope][recv] == nil {
							g.methodReturns[fe.scope][recv] = make(map[string][]string)
						}
						g.methodReturns[fe.scope][recv][dn.name] = rets
					}
				} else {
					g.byName[fe.scope][dn.name] = append(g.byName[fe.scope][dn.name], dn)
					if rets := extractReturnTypes(d); len(rets) > 0 {
						g.funcReturns[fe.scope][dn.name] = rets
					}
				}
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						key := "type:" + s.Name.Name
						id := scopePrefix(fe.scope) + key
						dn := &declNode{
							id:            id,
							key:           key,
							name:          s.Name.Name,
							file:          fe.rel,
							scope:         fe.scope,
							isType:        true,
							isExported:    fe.scope == scopeProd && ast.IsExported(s.Name.Name),
							usesReflect:   astNodeUsesReflect(s, aliases),
							usesConcur:    astNodeUsesConcurrency(s, aliases),
							node:          s,
							importAliases: aliases,
						}
						g.nodes[id] = dn
						g.byScopeKey[fe.scope][key] = dn
						g.byName[fe.scope][dn.name] = append(g.byName[fe.scope][dn.name], dn)
						if fe.scope == scopeProd {
							if it, ok := s.Type.(*ast.InterfaceType); ok && it.Methods != nil {
								for _, field := range it.Methods.List {
									for _, mn := range field.Names {
										g.ifaceMethods[mn.Name] = append(g.ifaceMethods[mn.Name], dn)
									}
								}
							}
							if st, ok := s.Type.(*ast.StructType); ok && st.Fields != nil {
								for _, field := range st.Fields.List {
									if len(field.Names) == 0 {
										if emb := receiverTypeName(field.Type); emb != "" {
											g.embeds[s.Name.Name] = append(g.embeds[s.Name.Name], emb)
										}
									}
								}
							}
						}
					case *ast.ValueSpec:
						for _, name := range s.Names {
							if name.Name == "_" {
								continue
							}
							key := "val:" + name.Name
							id := scopePrefix(fe.scope) + key
							dn := &declNode{
								id:            id,
								key:           key,
								name:          name.Name,
								file:          fe.rel,
								scope:         fe.scope,
								isExported:    fe.scope == scopeProd && ast.IsExported(name.Name),
								isMutableVar:  d.Tok == token.VAR,
								usesReflect:   astNodeUsesReflect(s, aliases),
								usesConcur:    astNodeUsesConcurrency(s, aliases),
								node:          s,
								importAliases: aliases,
							}
							g.nodes[id] = dn
							g.byScopeKey[fe.scope][key] = dn
							g.byName[fe.scope][dn.name] = append(g.byName[fe.scope][dn.name], dn)
						}
					}
				}
			}
		}
	}
	sort.Strings(g.allTestNames)

	// Connect type definitions <-> methods, embeds, and interface satisfaction.
	for _, sc := range []scopeKind{scopeProd, scopeTest, scopeXTest} {
		for recv, mmap := range g.methodsByType[sc] {
			typeNode := g.byScopeKey[sc]["type:"+recv]
			if typeNode == nil && sc == scopeTest {
				typeNode = g.byScopeKey[scopeProd]["type:"+recv]
			}
			for mname, mn := range mmap {
				if typeNode != nil {
					addEdge(mn.id, typeNode.id)
				}
				if sc == scopeProd {
					for _, ifaceNode := range g.ifaceMethods[mname] {
						addEdge(ifaceNode.id, mn.id)
					}
				}
			}
		}
	}
	for stName, embedded := range g.embeds {
		stNode := g.byScopeKey[scopeProd]["type:"+stName]
		if stNode == nil {
			continue
		}
		for _, emb := range embedded {
			if embNode := g.byScopeKey[scopeProd]["type:"+emb]; embNode != nil {
				addEdge(stNode.id, embNode.id)
			}
		}
	}

	// Pass 2: walk every declaration AST and add reference edges.
	for _, dn := range g.nodes {
		if dn.node == nil {
			continue
		}
		selfPkgAlias := ""
		protoAlias := ""
		for alias, imp := range dn.importAliases {
			if imp == p.impPath {
				selfPkgAlias = alias
			}
			if imp == idx.module+"/internal/proto" {
				protoAlias = alias
			}
		}
		localTypes := collectLocalVarTypes(g, dn.scope, dn.node)

		var walkExpr func(node ast.Node, ownerID string)
		walkExpr = func(node ast.Node, ownerID string) {
			if node == nil {
				return
			}
			ast.Inspect(node, func(cur ast.Node) bool {
				if cur == nil {
					return false
				}
				// Split RPC method-dispatch switch arms into virtual wire:<Method> nodes.
				if dn.scope == scopeProd {
					if sw, ok := cur.(*ast.SwitchStmt); ok && isMethodDispatchSwitch(sw, protoAlias, idx.protoByName, idx.protoByVal) {
						walkExpr(sw.Init, ownerID)
						walkExpr(sw.Tag, ownerID)
						for _, st := range sw.Body.List {
							cc, ok := st.(*ast.CaseClause)
							if !ok {
								continue
							}
							methods := extractCaseProtoMethods(cc.List, protoAlias, idx.protoByName, idx.protoByVal)
							if len(methods) > 0 {
								for _, m := range methods {
									wn := ensureWireNode(m)
									for _, bodyStmt := range cc.Body {
										walkExpr(bodyStmt, wn.id)
									}
								}
							} else {
								for _, e := range cc.List {
									walkExpr(e, ownerID)
								}
								for _, bodyStmt := range cc.Body {
									walkExpr(bodyStmt, ownerID)
								}
							}
						}
						return false
					}
					if ifs, ok := cur.(*ast.IfStmt); ok {
						if m := ifConditionProtoMethod(ifs.Cond, protoAlias, idx.protoByName, idx.protoByVal); m != "" {
							walkExpr(ifs.Init, ownerID)
							wn := ensureWireNode(m)
							walkExpr(ifs.Body, wn.id)
							walkExpr(ifs.Else, ownerID)
							return false
						}
					}
				}

				switch x := cur.(type) {
				case *ast.SelectorExpr:
					sel := x.Sel.Name
					if id, ok := x.X.(*ast.Ident); ok {
						if protoAlias != "" && id.Name == protoAlias && idx.protoByName[sel] != "" {
							// Only test/xtest callers connect to wire:<Method> nodes; prod code
							// referencing proto.MethodX in ACLs/tables does not call the handler.
							if dn.scope != scopeProd {
								wn := ensureWireNode(sel)
								addEdge(ownerID, wn.id)
							}
							return false
						}
						if dn.scope == scopeXTest && selfPkgAlias != "" && id.Name == selfPkgAlias {
							for _, target := range g.byName[scopeProd][sel] {
								addEdge(ownerID, target.id)
							}
							for _, target := range g.methodsByName[scopeProd][sel] {
								addEdge(ownerID, target.id)
							}
							return false
						}
						if _, isImport := dn.importAliases[id.Name]; isImport {
							return false
						}
						if lt := localTypes[id.Name]; lt != "" {
							linked := false
							if mn := lookupMethodWithEmbeds(g, dn.scope, lt, sel); mn != nil {
								addEdge(ownerID, mn.id)
								linked = true
							}
							if tn := lookupType(g, dn.scope, lt); tn != nil {
								addEdge(ownerID, tn.id)
							}
							if linked {
								return false
							}
							// Known concrete non-interface struct type that does NOT have method sel
							// (e.g. a field access like w.replies or f.root): don't jump to unrelated
							// structs' methods of the same name.
							if tn := lookupType(g, dn.scope, lt); tn != nil && !isInterfaceDecl(tn) {
								return false
							}
						}
					}
					// Conservative method match for dynamic/chained/interface receivers.
					linkMethodByName(g, dn.scope, ownerID, sel, addEdge)
					// Continue inspecting X (but not Sel ident) so nested calls in X are captured.
					walkExpr(x.X, ownerID)
					return false
				case *ast.BasicLit:
					if x.Kind == token.STRING && dn.scope != scopeProd {
						if val, err := strconv.Unquote(x.Value); err == nil {
							if m := idx.protoByVal[val]; m != "" {
								wn := ensureWireNode(m)
								addEdge(ownerID, wn.id)
							}
						}
					}
					return false
				case *ast.Ident:
					name := x.Name
					if name == "_" || name == "" {
						return false
					}
					if _, isImport := dn.importAliases[name]; isImport {
						return false
					}
					if dn.scope == scopeProd {
						for _, target := range g.byName[scopeProd][name] {
							addEdge(ownerID, target.id)
						}
					} else if dn.scope == scopeTest {
						for _, target := range g.byName[scopeTest][name] {
							addEdge(ownerID, target.id)
						}
						for _, target := range g.byName[scopeProd][name] {
							addEdge(ownerID, target.id)
						}
					} else {
						for _, target := range g.byName[scopeXTest][name] {
							addEdge(ownerID, target.id)
						}
					}
					return false
				}
				return true
			})
		}

		walkExpr(dn.node, dn.id)
	}
	return g
}

func ifConditionProtoMethod(cond ast.Expr, protoAlias string, protoByName, protoByVal map[string]string) string {
	bin, ok := cond.(*ast.BinaryExpr)
	if !ok {
		return ""
	}
	if bin.Op == token.LAND {
		if m := ifConditionProtoMethod(bin.X, protoAlias, protoByName, protoByVal); m != "" {
			return m
		}
		return ifConditionProtoMethod(bin.Y, protoAlias, protoByName, protoByVal)
	}
	if bin.Op != token.EQL {
		return ""
	}
	if sel, ok := bin.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Method" {
		return exprProtoMethod(bin.Y, protoAlias, protoByName, protoByVal)
	}
	if sel, ok := bin.Y.(*ast.SelectorExpr); ok && sel.Sel.Name == "Method" {
		return exprProtoMethod(bin.X, protoAlias, protoByName, protoByVal)
	}
	return ""
}

func extractReturnTypes(fn *ast.FuncDecl) []string {
	if fn == nil || fn.Type == nil || fn.Type.Results == nil {
		return nil
	}
	var out []string
	for _, field := range fn.Type.Results.List {
		tname := receiverTypeName(field.Type)
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for range count {
			out = append(out, tname)
		}
	}
	return out
}

func isInterfaceDecl(dn *declNode) bool {
	if dn == nil {
		return false
	}
	ts, ok := dn.node.(*ast.TypeSpec)
	if !ok {
		return false
	}
	_, isIface := ts.Type.(*ast.InterfaceType)
	return isIface
}

func collectLocalVarTypes(g *pkgGraph, sc scopeKind, n ast.Node) map[string]string {
	types := make(map[string]string)
	fn, ok := n.(*ast.FuncDecl)
	if !ok {
		return types
	}
	if fn.Recv != nil {
		for _, f := range fn.Recv.List {
			tname := receiverTypeName(f.Type)
			for _, id := range f.Names {
				if tname != "" {
					types[id.Name] = tname
				}
			}
		}
	}
	if fn.Type != nil && fn.Type.Params != nil {
		for _, f := range fn.Type.Params.List {
			tname := receiverTypeName(f.Type)
			for _, id := range f.Names {
				if tname != "" {
					types[id.Name] = tname
				}
			}
		}
	}
	lookupFuncRets := func(name string) []string {
		if r := g.funcReturns[sc][name]; len(r) > 0 {
			return r
		}
		if sc == scopeTest {
			return g.funcReturns[scopeProd][name]
		}
		return nil
	}
	lookupMethodRets := func(recv, name string) []string {
		if m := g.methodReturns[sc][recv]; m != nil && len(m[name]) > 0 {
			return m[name]
		}
		if sc != scopeProd {
			if m := g.methodReturns[scopeProd][recv]; m != nil && len(m[name]) > 0 {
				return m[name]
			}
		}
		return nil
	}
	var inferExpr func(e ast.Expr) []string
	inferExpr = func(e ast.Expr) []string {
		switch x := e.(type) {
		case *ast.UnaryExpr:
			if x.Op == token.AND {
				return inferExpr(x.X)
			}
		case *ast.CompositeLit:
			if t := receiverTypeName(x.Type); t != "" {
				return []string{t}
			}
		case *ast.Ident:
			if t := types[x.Name]; t != "" {
				return []string{t}
			}
		case *ast.CallExpr:
			switch fun := x.Fun.(type) {
			case *ast.Ident:
				if fun.Name == "new" && len(x.Args) == 1 {
					if t := receiverTypeName(x.Args[0]); t != "" {
						return []string{t}
					}
				}
				return lookupFuncRets(fun.Name)
			case *ast.SelectorExpr:
				rx := inferExpr(fun.X)
				if len(rx) > 0 && rx[0] != "" {
					return lookupMethodRets(rx[0], fun.Sel.Name)
				}
			}
		}
		return nil
	}
	if fn.Body != nil {
		ast.Inspect(fn.Body, func(cur ast.Node) bool {
			switch st := cur.(type) {
			case *ast.AssignStmt:
				if st.Tok == token.DEFINE || st.Tok == token.ASSIGN {
					if len(st.Rhs) == 1 && len(st.Lhs) >= 1 {
						rets := inferExpr(st.Rhs[0])
						for i, lhs := range st.Lhs {
							if id, ok := lhs.(*ast.Ident); ok && i < len(rets) && rets[i] != "" {
								types[id.Name] = rets[i]
							}
						}
					} else if len(st.Lhs) == len(st.Rhs) {
						for i, lhs := range st.Lhs {
							id, ok := lhs.(*ast.Ident)
							if !ok {
								continue
							}
							if rets := inferExpr(st.Rhs[i]); len(rets) > 0 && rets[0] != "" {
								types[id.Name] = rets[0]
							}
						}
					}
				}
			case *ast.ValueSpec:
				if t := receiverTypeName(st.Type); t != "" {
					for _, id := range st.Names {
						types[id.Name] = t
					}
				}
			}
			return true
		})
	}
	return types
}

func lookupType(g *pkgGraph, sc scopeKind, name string) *declNode {
	if n := g.byScopeKey[sc]["type:"+name]; n != nil {
		return n
	}
	if sc == scopeTest {
		return g.byScopeKey[scopeProd]["type:"+name]
	}
	return nil
}

func lookupMethodWithEmbeds(g *pkgGraph, sc scopeKind, typeName, method string) *declNode {
	if m := g.methodsByType[sc][typeName][method]; m != nil {
		return m
	}
	if sc != scopeProd {
		if m := g.methodsByType[scopeProd][typeName][method]; m != nil {
			return m
		}
	}
	seen := map[string]bool{typeName: true}
	q := []string{typeName}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for _, emb := range g.embeds[cur] {
			if seen[emb] {
				continue
			}
			seen[emb] = true
			if m := g.methodsByType[scopeProd][emb][method]; m != nil {
				return m
			}
			q = append(q, emb)
		}
	}
	return nil
}

func linkMethodByName(g *pkgGraph, sc scopeKind, ownerID, sel string, addEdge func(string, string)) {
	for _, target := range g.methodsByName[sc][sel] {
		addEdge(ownerID, target.id)
	}
	if sc != scopeProd {
		for _, target := range g.methodsByName[scopeProd][sel] {
			addEdge(ownerID, target.id)
		}
	}
}

func (g *pkgGraph) reverseWalk(seeds []string) map[string]bool {
	visited := make(map[string]bool, len(seeds))
	q := make([]string, 0, len(seeds))
	for _, s := range seeds {
		if s != "" && !visited[s] {
			visited[s] = true
			q = append(q, s)
		}
	}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		for next := range g.revAdj[cur] {
			if !visited[next] {
				visited[next] = true
				q = append(q, next)
			}
		}
	}
	return visited
}

func (g *pkgGraph) testsFromReachable(reached map[string]bool) []string {
	var tests []string
	for id := range reached {
		if dn := g.nodes[id]; dn != nil && dn.isTopTest {
			tests = append(tests, dn.name)
		}
	}
	sort.Strings(tests)
	return tests
}

// exportedReachable returns exported prod symbol names and changed method names
// reachable from the seed prod decls (for cross-package reverse-dep pruning).
func (g *pkgGraph) exportedReachable(seeds []string) (symbols map[string]bool, methods map[string]bool) {
	symbols = make(map[string]bool)
	methods = make(map[string]bool)
	reached := g.reverseWalk(seeds)
	for id := range reached {
		dn := g.nodes[id]
		if dn == nil || dn.scope != scopeProd {
			continue
		}
		if dn.isMethod {
			if ast.IsExported(dn.name) {
				methods[dn.name] = true
				if dn.recvType != "" && ast.IsExported(dn.recvType) {
					symbols[dn.recvType] = true
				}
			}
		} else if dn.isExported {
			symbols[dn.name] = true
		}
	}
	return symbols, methods
}

// --- Consumer Exported-Symbol Filtering ---

type consumerMatch struct {
	matchedProd bool
	matchedTest bool
	dotOrBlank  bool
	seedNodeIDs []string
}

func inspectConsumer(idx *repoIndex, consumer *pkgInfo, depImp string, symbols, methods map[string]bool, gCache map[string]*pkgGraph) consumerMatch {
	var cm consumerMatch
	g := getGraph(idx, consumer, gCache)
	checkScope := func(files []string, sc scopeKind) bool {
		any := false
		for _, relPath := range files {
			file := g.parsedFiles[relPath]
			if file == nil {
				continue
			}
			alias := ""
			importsDep := false
			for _, spec := range file.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil || imp != depImp {
					continue
				}
				importsDep = true
				if spec.Name != nil {
					alias = spec.Name.Name
				} else if dp := idx.byImp[depImp]; dp != nil && dp.pkgName != "" {
					alias = dp.pkgName
				} else {
					parts := strings.Split(depImp, "/")
					alias = parts[len(parts)-1]
				}
				if alias == "." || alias == "_" {
					cm.dotOrBlank = true
					return true
				}
			}
			if !importsDep {
				continue
			}
			// Check each top-level declaration in this file for references to alias.<sym> or .<method>.
			initIdx := 0
			scopePrefix := "prod:"
			if sc == scopeTest {
				scopePrefix = "test:"
			} else if sc == scopeXTest {
				scopePrefix = "xtest:"
			}
			for _, decl := range file.Decls {
				var declIDs []string
				switch d := decl.(type) {
				case *ast.FuncDecl:
					declIDs = append(declIDs, scopePrefix+declKeyForFunc(d, &initIdx))
				case *ast.GenDecl:
					if d.Tok == token.IMPORT {
						continue
					}
					for _, sp := range d.Specs {
						switch s := sp.(type) {
						case *ast.TypeSpec:
							declIDs = append(declIDs, scopePrefix+"type:"+s.Name.Name)
						case *ast.ValueSpec:
							for _, n := range s.Names {
								if n.Name != "_" {
									declIDs = append(declIDs, scopePrefix+"val:"+n.Name)
								}
							}
						}
					}
				}
				hit := false
				ast.Inspect(decl, func(cur ast.Node) bool {
					if hit {
						return false
					}
					sel, ok := cur.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == alias {
						if symbols[sel.Sel.Name] || methods[sel.Sel.Name] {
							hit = true
							return false
						}
					}
					if methods[sel.Sel.Name] {
						hit = true
						return false
					}
					return true
				})
				if hit {
					any = true
					for _, id := range declIDs {
						if g.nodes[id] != nil {
							addUnique(&cm.seedNodeIDs, id)
						}
					}
				}
			}
		}
		return any
	}
	cm.matchedProd = checkScope(consumer.prodFiles, scopeProd)
	t1 := checkScope(consumer.testFiles, scopeTest)
	t2 := checkScope(consumer.xtestFiles, scopeXTest)
	cm.matchedTest = t1 || t2
	return cm
}

func getGraph(idx *repoIndex, p *pkgInfo, cache map[string]*pkgGraph) *pkgGraph {
	if g, ok := cache[p.rel]; ok {
		return g
	}
	g := buildPkgGraph(idx, p)
	cache[p.rel] = g
	return g
}

// --- Backend-Bridge Isolation Helpers ---

func splitIdentWords(s string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) && len(cur) > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

func containsWordToken(s, kind string) bool {
	return slices.Contains(splitIdentWords(s), kind)
}

func backendKindForPkg(pkgRel string, kinds []string) string {
	dir := strings.TrimPrefix(pkgRel, "./")
	const prefix = "internal/daemon/backend/"
	rest, ok := strings.CutPrefix(dir, prefix)
	if !ok || rest == "" {
		return ""
	}
	first := strings.SplitN(rest, "/", 2)[0]
	if slices.Contains(kinds, first) {
		return first
	}
	return ""
}

// selectBackendBridgeSeeds finds test/helper declarations in downstream
// backend-neutral packages (internal/daemon, cmd/mogud) that exercise <kind>
// or generic backend registry / multi-backend wiring.
func selectBackendBridgeSeeds(idx *repoIndex, g *pkgGraph, kind string) []string {
	kindImpPrefix := idx.module + "/internal/daemon/backend/" + kind
	backendImp := idx.module + "/internal/daemon/backend"
	var seeds []string
	for _, dn := range g.nodes {
		if dn.scope == scopeProd || dn.node == nil {
			continue
		}
		base := filepath.Base(dn.file)
		// Generic registry / multi-backend / CLI init+doctor files: seed their
		// top-level Test* functions directly (avoid seeding local mock struct methods
		// like Open/Close/Send that collide by name with unrelated fixtures).
		if strings.HasPrefix(base, "backend_") || base == "backends_test.go" ||
			strings.HasPrefix(base, "multi_backend") || base == "doctor_test.go" || base == "init_test.go" {
			if dn.isTopTest {
				addUnique(&seeds, dn.id)
			}
			continue
		}
		// File name explicitly names <kind>: seed its top-level Test* functions directly
		// plus kind-named helpers (never generic mock struct methods like call/fails/start).
		if containsWordToken(base, kind) {
			if dn.isTopTest || (!dn.isMethod && containsWordToken(dn.name, kind)) {
				addUnique(&seeds, dn.id)
			}
			continue
		}
		if containsWordToken(dn.name, kind) {
			addUnique(&seeds, dn.id)
			continue
		}
		// Inspect AST for backend/<kind> imports, registry calls, or <kind> literals.
		kindAliases := map[string]bool{}
		backendAlias := ""
		for alias, imp := range dn.importAliases {
			if imp == kindImpPrefix || strings.HasPrefix(imp, kindImpPrefix+"/") {
				kindAliases[alias] = true
			}
			if imp == backendImp {
				backendAlias = alias
			}
		}
		hit := false
		ast.Inspect(dn.node, func(cur ast.Node) bool {
			if hit {
				return false
			}
			switch x := cur.(type) {
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok {
					if kindAliases[id.Name] {
						hit = true
						return false
					}
					if backendAlias != "" && id.Name == backendAlias {
						switch x.Sel.Name {
						case "Factories", "Lookup", "Configure", "Default":
							hit = true
							return false
						}
					}
				}
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok && id.Name == "Driver" {
					if lit, ok := x.Value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if val, err := strconv.Unquote(lit.Value); err == nil && strings.EqualFold(val, kind) {
							hit = true
							return false
						}
					}
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING {
					if val, err := strconv.Unquote(x.Value); err == nil {
						low := strings.ToLower(val)
						if strings.Contains(low, "fake_"+kind) || strings.Contains(low, "handoff_"+kind) ||
							strings.Contains(low, "fake_rpc.py") && containsWordToken(dn.file+dn.name, kind) {
							hit = true
							return false
						}
					}
				}
			}
			return true
		})
		if hit {
			addUnique(&seeds, dn.id)
		}
	}
	return seeds
}

// --- Exact Archtest Triggering ---

func computeArchtest(idx *repoIndex, changes []Change, diffs []*fileDiff) ArchtestPlan {
	if idx.byRel["./internal/archtest"] == nil {
		return ArchtestPlan{}
	}
	var fullReasons []string
	var focusedTests []string
	var focusedReasons []string

	isTestBoundarySource := func(path string) bool {
		return strings.HasSuffix(path, "_test.go") ||
			path == "cmd/mogud/testdata/native-wire.go" ||
			path == "tests/multi-backend/rollback-probe.go"
	}

	diffByPath := make(map[string]*fileDiff, len(diffs))
	for _, fd := range diffs {
		diffByPath[fd.path] = fd
	}

	for _, ch := range changes {
		paths := []string{ch.Path}
		if ch.Status == "R" && ch.OldPath != "" {
			paths = append(paths, ch.OldPath)
		}
		for _, p := range paths {
			if p == "go.mod" {
				addUnique(&fullReasons, "go.mod changed")
				continue
			}
			if strings.HasPrefix(p, "internal/archtest/") {
				addUnique(&fullReasons, "archtest changed: "+p)
				continue
			}
			if !strings.HasSuffix(p, ".go") {
				continue
			}
			inBackendTree := p == "internal/daemon/backend" || strings.HasPrefix(p, "internal/daemon/backend/")
			topBackendFile := inBackendTree && filepath.ToSlash(filepath.Dir(p)) == "internal/daemon/backend"
			isTest := isTestBoundarySource(p)
			fd := diffByPath[p]

			if topBackendFile && !isTest && (ch.Status == "A" || ch.Status == "D" || ch.Status == "R") {
				addUnique(&fullReasons, "backend factory file added/removed: "+p)
				continue
			}
			if !isTest && (ch.Status == "A" || ch.Status == "D" || ch.Status == "R") {
				addUnique(&fullReasons, "prod Go file added/removed: "+p)
				continue
			}
			if !isTest && fd != nil && (fd.importsChanged || fd.directivesChanged) {
				addUnique(&fullReasons, "prod imports/build-tags changed: "+p)
				continue
			}
			if inBackendTree {
				// backend_boundary_test.go skips internal/daemon/backend entirely,
				// backend_test.go only walks driver/execution/catalog,
				// and deps_test.go only checks prod imports (already checked above).
				continue
			}
			if isTest {
				// backend_boundary_test.go uses parser.ImportsOnly for test sources.
				if ch.Status == "A" || ch.Status == "R" || (fd != nil && fd.importsChanged) {
					addUnique(&focusedTests, "TestBackendBoundaries")
					addUnique(&focusedReasons, "test imports changed outside backend/: "+p)
				}
				continue
			}
			// Modified prod file outside backend/ with unchanged imports.
			if fd == nil || !fd.semanticNoOp {
				addUnique(&focusedTests, "TestBackendBoundaries")
				addUnique(&focusedReasons, "prod code modified outside backend/: "+p)
				if strings.HasPrefix(p, "internal/daemon/driver/") ||
					strings.HasPrefix(p, "internal/daemon/execution/") ||
					strings.HasPrefix(p, "internal/daemon/catalog/") {
					addUnique(&focusedTests, "TestMultiBackendNeutralWire")
					addUnique(&focusedReasons, "neutral daemon package modified: "+p)
				}
			}
		}
	}

	if len(fullReasons) > 0 {
		return ArchtestPlan{Needed: true, Reasons: fullReasons}
	}
	if len(focusedTests) > 0 {
		sort.Strings(focusedTests)
		pat := "^" + focusedTests[0] + "$"
		if len(focusedTests) > 1 {
			pat = "^(" + strings.Join(focusedTests, "|") + ")$"
		}
		return ArchtestPlan{Needed: true, RunPattern: pat, Reasons: focusedReasons}
	}
	return ArchtestPlan{Needed: false}
}

// --- Main Impact Analysis Orchestrator ---

func packageMatchesPrefix(pkgRel string, prefixes []string) bool {
	dir := strings.TrimPrefix(pkgRel, "./")
	for _, p := range prefixes {
		if dir == p || strings.HasPrefix(dir, p+"/") {
			return true
		}
	}
	return false
}

func isConcurrencyRevdepTarget(pkgRel string, prefixes []string) bool {
	return pkgRel == "./internal/daemon" || pkgRel == "./cmd/mogud" || packageMatchesPrefix(pkgRel, prefixes)
}

func findOwningPkg(idx *repoIndex, path string) string {
	cur := filepath.ToSlash(path)
	for strings.Contains(cur, "/") {
		cur = cur[:strings.LastIndex(cur, "/")]
		if p := idx.byRel["./"+cur]; p != nil {
			return p.rel
		}
	}
	if idx.byRel["."] != nil {
		return "."
	}
	return ""
}

type pkgAccum struct {
	pkg             string
	wholePkg        bool
	wholeReasons    []string
	focusedTests    map[string]bool
	focusedReasons  []string
	reasons         []string
	race            bool
	raceReasons     []string
	prodTouched     bool
	testTouched     bool
	directlyChanged bool
}

func analyze(root string, req Request) (Response, error) {
	idx, err := scanRepo(root, req.GOOS, req.GOARCH)
	if err != nil {
		return Response{}, err
	}
	refs := resolveGitRefs(root, req)

	var raceFileRes []*regexp.Regexp
	for _, pat := range req.RaceFilePatterns {
		if re, err := regexp.Compile(pat); err == nil {
			raceFileRes = append(raceFileRes, re)
		}
	}

	accums := make(map[string]*pkgAccum)
	getAccum := func(rel string) *pkgAccum {
		if a, ok := accums[rel]; ok {
			return a
		}
		a := &pkgAccum{pkg: rel, focusedTests: make(map[string]bool)}
		accums[rel] = a
		return a
	}

	gCache := make(map[string]*pkgGraph)
	var allDiffs []*fileDiff
	diffsByPkg := make(map[string][]*fileDiff)
	var fullReasons []string

	// Process extra packages (e.g. fake fixtures, embedded testdata).
	for _, rel := range req.ExtraPkgs {
		if idx.byRel[rel] == nil {
			continue
		}
		a := getAccum(rel)
		a.wholePkg = true
		for _, r := range req.ExtraReasons[rel] {
			addUnique(&a.reasons, r)
			addUnique(&a.wholeReasons, r)
		}
	}

	// Step 1: diff all changed Go files and group by package.
	for _, ch := range req.Changes {
		if ch.Path == "go.mod" || ch.Path == "go.sum" {
			addUnique(&fullReasons, "dependency manifest "+ch.Path)
			continue
		}
		// Handle renames by also recording old path if in a different package.
		if ch.Status == "R" && ch.OldPath != "" && strings.HasSuffix(ch.OldPath, ".go") {
			oldPkg := findOwningPkg(idx, ch.OldPath)
			newPkg := findOwningPkg(idx, ch.Path)
			if oldPkg == "" {
				addUnique(&fullReasons, "removed Go package ("+ch.OldPath+")")
			} else if oldPkg != newPkg {
				delCh := Change{Status: "D", Path: ch.OldPath}
				fd := analyzeFileDiff(idx, refs, delCh, oldPkg)
				allDiffs = append(allDiffs, fd)
				diffsByPkg[oldPkg] = append(diffsByPkg[oldPkg], fd)
			}
		}

		if !strings.HasSuffix(ch.Path, ".go") {
			// Non-Go files inside a Go package (e.g. embedded JSON/assets, excluding testdata).
			if !strings.Contains("/"+ch.Path, "/testdata/") && !strings.HasPrefix(ch.Path, "web/") &&
				!strings.HasPrefix(ch.Path, "docs/") && !strings.HasPrefix(ch.Path, "tests/") &&
				!strings.HasPrefix(ch.Path, "examples/") && !strings.HasPrefix(ch.Path, ".github/") {
				if pkgRel := findOwningPkg(idx, ch.Path); pkgRel != "" {
					a := getAccum(pkgRel)
					a.directlyChanged = true
					a.prodTouched = true
					a.wholePkg = true
					addUnique(&a.reasons, "changed package asset "+ch.Path)
					addUnique(&a.wholeReasons, "embedded/package asset "+ch.Path)
				}
			}
			continue
		}
		if strings.Contains("/"+ch.Path, "/testdata/") {
			continue
		}
		pkgRel := findOwningPkg(idx, ch.Path)
		if pkgRel == "" {
			if ch.Status == "D" {
				addUnique(&fullReasons, "removed Go package ("+ch.Path+")")
			}
			continue
		}
		if pkgRel == "./internal/archtest" {
			// Handled via computeArchtest below.
			continue
		}
		fd := analyzeFileDiff(idx, refs, ch, pkgRel)
		allDiffs = append(allDiffs, fd)
		diffsByPkg[pkgRel] = append(diffsByPkg[pkgRel], fd)
	}

	archPlan := computeArchtest(idx, req.Changes, allDiffs)

	if len(fullReasons) > 0 {
		return Response{
			Full:        true,
			FullReasons: fullReasons,
			Archtest:    archPlan,
		}, nil
	}

	// Detect backend-bridge isolation: are all changed prod packages strictly
	// within a single backend/<kind>/... subtree?
	isolatedKind := ""
	prodPkgs := []string{}
	for pkgRel, fds := range diffsByPkg {
		hasSemanticProd := false
		for _, fd := range fds {
			if !fd.isTest && !fd.semanticNoOp {
				hasSemanticProd = true
				break
			}
		}
		if hasSemanticProd {
			prodPkgs = append(prodPkgs, pkgRel)
		}
	}
	if len(prodPkgs) > 0 && len(idx.backends) > 0 {
		candidate := backendKindForPkg(prodPkgs[0], idx.backends)
		if candidate != "" {
			allMatch := true
			for _, pr := range prodPkgs[1:] {
				if backendKindForPkg(pr, idx.backends) != candidate {
					allMatch = false
					break
				}
			}
			if allMatch {
				isolatedKind = candidate
			}
		}
	}

	// Step 2: intra-package AST focusing + exported-symbol sets + per-package race detection.
	type revdepSeed struct {
		pkgRel     string
		exportAll  bool
		symbols    map[string]bool
		methods    map[string]bool
		race       bool
		raceReason string
	}
	var revSeeds []revdepSeed

	for _, pkgRel := range sortedKeys(diffsByPkg) {
		p := idx.byRel[pkgRel]
		if p == nil {
			continue
		}
		fds := diffsByPkg[pkgRel]
		allNoOp := true
		for _, fd := range fds {
			if !fd.semanticNoOp {
				allNoOp = false
				break
			}
		}
		if allNoOp {
			continue
		}

		a := getAccum(pkgRel)
		a.directlyChanged = true
		g := getGraph(idx, p, gCache)

		var prodSeedIDs []string
		var testSeedIDs []string
		exportAll := false

		for _, fd := range fds {
			if fd.semanticNoOp {
				continue
			}
			if fd.isTest {
				a.testTouched = true
			} else {
				a.prodTouched = true
			}
			addUnique(&a.reasons, "changed "+fd.path)

			// Race triggers: package prefix, file pattern, or AST concurrency.
			if packageMatchesPrefix(pkgRel, req.RacePackagePrefixes) {
				a.race = true
				addUnique(&a.raceReasons, "concurrency/lifecycle package "+p.dir)
			}
			if !fd.isTest {
				for _, re := range raceFileRes {
					if re.MatchString(fd.path) {
						a.race = true
						addUnique(&a.raceReasons, "session-lifecycle file "+fd.path)
					}
				}
			}

			if fd.fallbackWholePkg {
				a.wholePkg = true
				addUnique(&a.wholeReasons, "directives/blank-import/delete in "+fd.path)
				if !fd.isTest {
					exportAll = true
				}
			}
			if fd.initChanged {
				a.wholePkg = true
				addUnique(&a.wholeReasons, "init() modified in "+fd.path)
				if !fd.isTest {
					exportAll = true
				}
			}
			if fd.testMainChanged {
				a.wholePkg = true
				addUnique(&a.wholeReasons, "TestMain() modified in "+fd.path)
			}

			sc := scopeProd
			if fd.isTest {
				if fd.isXTest {
					sc = scopeXTest
				} else {
					sc = scopeTest
				}
			}

			for wireMethod := range fd.changedWireMethods {
				wid := "wire:" + wireMethod
				if g.nodes[wid] != nil {
					addUnique(&prodSeedIDs, wid)
				} else {
					a.wholePkg = true
					addUnique(&a.wholeReasons, "unmatched wire dispatch "+wireMethod)
				}
			}

			for declKey := range fd.changedDeclKeys {
				dn := g.byScopeKey[sc][declKey]
				if dn == nil {
					// Deleted declaration from old file.
					if !fd.isTest {
						exportAll = true
						a.wholePkg = true
						addUnique(&a.wholeReasons, "removed decl "+declKey+" in "+fd.path)
					}
					continue
				}
				if fd.isTest {
					addUnique(&testSeedIDs, dn.id)
					if dn.usesConcur {
						a.race = true
						addUnique(&a.raceReasons, "concurrency primitives in "+fd.path+":"+dn.name)
					}
				} else {
					addUnique(&prodSeedIDs, dn.id)
					if dn.usesConcur {
						a.race = true
						addUnique(&a.raceReasons, "concurrency primitives in "+fd.path+":"+dn.name)
					}
					if dn.usesReflect {
						a.wholePkg = true
						addUnique(&a.wholeReasons, "reflect usage in "+fd.path+":"+dn.name)
					}
					if dn.isMethod && genericInterfaceMethods[dn.name] {
						a.wholePkg = true
						addUnique(&a.wholeReasons, "generic interface method "+dn.name+" in "+fd.path)
					}
					if dn.isMutableVar && len(g.revAdj[dn.id]) > maxMutableVarRefs {
						a.wholePkg = true
						addUnique(&a.wholeReasons, "shared package var "+dn.name+" in "+fd.path)
					}
					if dn.isType {
						// Type definition changed: also seed all methods on this type.
						for _, mn := range g.methodsByType[scopeProd][dn.name] {
							addUnique(&prodSeedIDs, mn.id)
						}
					}
				}
			}
			// For modified prod files, check file-level concurrency too if newAST exists.
			if !fd.isTest && !a.race && fd.newAST != nil {
				aliases := importAliasesForFile(fd.newAST, idx)
				if astNodeUsesConcurrency(fd.newAST, aliases) {
					a.race = true
					addUnique(&a.raceReasons, "concurrency primitives in "+fd.path)
				}
			}
		}

		// Compute intra-package focused tests.
		if !a.wholePkg && p.hasTests() {
			allSeeds := append(append([]string{}, prodSeedIDs...), testSeedIDs...)
			reached := g.reverseWalk(allSeeds)
			tests := g.testsFromReachable(reached)
			// For test-only edits, check concurrency on the focused test functions too
			// (e.g. editing a helper called by a concurrent test).
			if !a.race && !a.prodTouched {
				for _, tname := range tests {
					for _, sc := range []scopeKind{scopeTest, scopeXTest} {
						if dn := g.byScopeKey[sc]["func:"+tname]; dn != nil && dn.usesConcur {
							a.race = true
							addUnique(&a.raceReasons, "concurrency primitives in "+dn.file+":"+tname)
							break
						}
					}
					if a.race {
						break
					}
				}
			}
			tooSmallForProdFocus := a.prodTouched && g.totalTests < minTestsForProdFocus
			if tooSmallForProdFocus || len(tests) == 0 || float64(len(tests)) > float64(g.totalTests)*maxFocusRatio {
				a.wholePkg = true
			} else {
				for _, t := range tests {
					a.focusedTests[t] = true
				}
			}
		}

		// Prepare cross-package reverse-dependency expansion for prod changes.
		if a.prodTouched {
			syms, meths := g.exportedReachable(prodSeedIDs)
			if exportAll || len(syms) > 0 || len(meths) > 0 {
				rr := ""
				if a.race {
					rr = "concurrent dependency " + pkgRel
				}
				revSeeds = append(revSeeds, revdepSeed{
					pkgRel:     pkgRel,
					exportAll:  exportAll,
					symbols:    syms,
					methods:    meths,
					race:       a.race,
					raceReason: rr,
				})
			}
		}
	}

	// Step 3: Exported-symbol-pruned transitive prod revdeps + 1-hop test revdeps
	// (with backend-bridge isolation when changes stay within a single backend/<kind>).
	type queueItem struct {
		pkgRel     string
		origin     string
		exportAll  bool
		symbols    map[string]bool
		methods    map[string]bool
		race       bool
		raceReason string
	}
	var queue []queueItem
	for _, rs := range revSeeds {
		queue = append(queue, queueItem{
			pkgRel:     rs.pkgRel,
			origin:     rs.pkgRel,
			exportAll:  rs.exportAll,
			symbols:    rs.symbols,
			methods:    rs.methods,
			race:       rs.race,
			raceReason: rs.raceReason,
		})
	}
	visitedEdge := make(map[string]bool)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		curPkg := idx.byRel[cur.pkgRel]
		if curPkg == nil {
			continue
		}

		// 3a. Production importers (transitive closure).
		for _, depRel := range idx.prodRdeps[curPkg.impPath] {
			edgeKey := cur.pkgRel + "->prod:" + depRel
			if visitedEdge[edgeKey] {
				continue
			}
			visitedEdge[edgeKey] = true
			depPkg := idx.byRel[depRel]
			if depPkg == nil || depRel == "./internal/archtest" {
				continue
			}

			// Backend-bridge isolation: when editing backend/<kind>/..., stop
			// blanket propagation across ./internal/daemon/backend -> daemon/mogud
			// and instead apply targeted bridge selection below!
			if isolatedKind != "" && cur.pkgRel == "./internal/daemon/backend" &&
				(depRel == "./internal/daemon" || depRel == "./cmd/mogud") {
				continue
			}

			// Check if consumer actually uses any modified exported symbol from curPkg.
			var match consumerMatch
			if cur.exportAll {
				match = consumerMatch{matchedProd: true, dotOrBlank: true}
			} else {
				match = inspectConsumer(idx, depPkg, curPkg.impPath, cur.symbols, cur.methods, gCache)
				if !match.matchedProd && !match.dotOrBlank {
					continue
				}
			}

			a := getAccum(depRel)
			addUnique(&a.reasons, "reverse dependency of "+cur.origin)
			if cur.race && isConcurrencyRevdepTarget(depRel, req.RacePackagePrefixes) {
				a.race = true
				addUnique(&a.raceReasons, cur.raceReason)
			}

			// If consumer is large and not dot/blank imported, try focused revdep tests.
			if depPkg.hasTests() && !a.wholePkg {
				g := getGraph(idx, depPkg, gCache)
				if match.dotOrBlank || g.totalTests < minTestsForProdFocus || len(match.seedNodeIDs) == 0 {
					a.wholePkg = true
				} else {
					reached := g.reverseWalk(match.seedNodeIDs)
					tests := g.testsFromReachable(reached)
					if len(tests) == 0 || float64(len(tests)) > float64(g.totalTests)*maxFocusRatio {
						a.wholePkg = true
					} else {
						for _, t := range tests {
							a.focusedTests[t] = true
						}
					}
				}
			}

			// Propagate downstream from depPkg's affected exported symbols.
			if isolatedKind != "" && depRel == "./internal/daemon/backend" {
				// Registration in backend/<kind>.go bridges via init(), so run
				// backend registry tests and handle daemon/mogud via targeted bridge
				// (do not fan out through backend/index.go's test importers like catalog).
				a.wholePkg = true
				continue
			}

			if match.dotOrBlank {
				queue = append(queue, queueItem{
					pkgRel:     depRel,
					origin:     cur.origin,
					exportAll:  true,
					race:       cur.race,
					raceReason: cur.raceReason,
				})
			} else {
				g := getGraph(idx, depPkg, gCache)
				nextSyms, nextMeths := g.exportedReachable(match.seedNodeIDs)
				if len(nextSyms) > 0 || len(nextMeths) > 0 {
					queue = append(queue, queueItem{
						pkgRel:     depRel,
						origin:     cur.origin,
						symbols:    nextSyms,
						methods:    nextMeths,
						race:       cur.race,
						raceReason: cur.raceReason,
					})
				}
			}
		}

		// 3b. Test-only importers (STRICTLY 1-hop; NEVER re-queued into prodRdeps!).
		for _, depRel := range idx.testRdeps[curPkg.impPath] {
			if depRel == "./internal/archtest" || depRel == cur.pkgRel {
				continue
			}
			// When backend-bridge isolation is active, Step 4 handles internal/daemon
			// and cmd/mogud with full bridge-aware focusing (including assembly files).
			if isolatedKind != "" && (depRel == "./internal/daemon" || depRel == "./cmd/mogud") {
				continue
			}
			depPkg := idx.byRel[depRel]
			if depPkg == nil || !depPkg.hasTests() {
				continue
			}
			var match consumerMatch
			if cur.exportAll {
				match = consumerMatch{matchedTest: true, dotOrBlank: true}
			} else {
				match = inspectConsumer(idx, depPkg, curPkg.impPath, cur.symbols, cur.methods, gCache)
				if !match.matchedTest && !match.dotOrBlank {
					continue
				}
			}
			a := getAccum(depRel)
			addUnique(&a.reasons, "test reverse dependency of "+cur.origin)
			if cur.race && isConcurrencyRevdepTarget(depRel, req.RacePackagePrefixes) {
				a.race = true
				addUnique(&a.raceReasons, cur.raceReason)
			}
			if !a.wholePkg {
				g := getGraph(idx, depPkg, gCache)
				if match.dotOrBlank || g.totalTests < minTestsForProdFocus || len(match.seedNodeIDs) == 0 {
					a.wholePkg = true
				} else {
					reached := g.reverseWalk(match.seedNodeIDs)
					tests := g.testsFromReachable(reached)
					if len(tests) == 0 || float64(len(tests)) > float64(g.totalTests)*maxFocusRatio {
						a.wholePkg = true
					} else {
						for _, t := range tests {
							a.focusedTests[t] = true
						}
					}
				}
			}
		}
	}

	// Step 4: Backend-bridge targeted selection in internal/daemon and cmd/mogud
	// when all prod changes stayed inside a single backend/<kind>/... subtree.
	if isolatedKind != "" {
		// Ensure backend registry package runs when any backend/<kind> prod package changed.
		anyKindRace := false
		for _, pr := range prodPkgs {
			if a := accums[pr]; a != nil && a.race {
				anyKindRace = true
				break
			}
		}
		if idx.byRel["./internal/daemon/backend"] != nil {
			ba := getAccum("./internal/daemon/backend")
			ba.wholePkg = true
			addUnique(&ba.reasons, "backend registry for "+isolatedKind)
			if anyKindRace {
				ba.race = true
				addUnique(&ba.raceReasons, "concurrent backend "+isolatedKind)
			}
		}
		for _, bridgeRel := range []string{"./internal/daemon", "./cmd/mogud"} {
			bp := idx.byRel[bridgeRel]
			if bp == nil || !bp.hasTests() {
				continue
			}
			g := getGraph(idx, bp, gCache)
			seeds := selectBackendBridgeSeeds(idx, g, isolatedKind)
			if len(seeds) == 0 {
				continue
			}
			reached := g.reverseWalk(seeds)
			tests := g.testsFromReachable(reached)
			if len(tests) == 0 {
				continue
			}
			a := getAccum(bridgeRel)
			addUnique(&a.reasons, fmt.Sprintf("backend bridge for %s (%d/%d tests)", isolatedKind, len(tests), g.totalTests))
			if anyKindRace {
				a.race = true
				addUnique(&a.raceReasons, "concurrent backend "+isolatedKind)
			}
			if !a.wholePkg {
				if float64(len(tests)) > float64(g.totalTests)*maxFocusRatio {
					a.wholePkg = true
				} else {
					for _, t := range tests {
						a.focusedTests[t] = true
					}
				}
			}
		}
	}

	// Step 5: Build deterministic sorted output package list.
	var outPkgs []PkgPlan
	for _, pkgRel := range sortedKeysAccum(accums) {
		a := accums[pkgRel]
		p := idx.byRel[pkgRel]
		if p == nil {
			continue
		}
		// Skip revdeps that have zero tests (keep directly changed packages so build errors are caught).
		if !p.hasTests() && !a.directlyChanged {
			continue
		}
		plan := PkgPlan{
			Pkg:         pkgRel,
			Mode:        "package",
			Race:        a.race,
			RaceReasons: a.raceReasons,
			Reasons:     a.reasons,
		}
		if g, ok := gCache[pkgRel]; ok {
			plan.TotalTests = g.totalTests
		}
		if !a.wholePkg && len(a.focusedTests) > 0 {
			tests := make([]string, 0, len(a.focusedTests))
			for t := range a.focusedTests {
				tests = append(tests, t)
			}
			sort.Strings(tests)
			plan.Mode = "focused"
			plan.TestCount = len(tests)
			if len(tests) == 1 {
				plan.RunPattern = "^" + tests[0] + "$"
			} else {
				plan.RunPattern = "^(" + strings.Join(tests, "|") + ")$"
			}
		}
		outPkgs = append(outPkgs, plan)
	}

	return Response{
		Full:     false,
		Packages: outPkgs,
		Archtest: archPlan,
	}, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeysAccum(m map[string]*pkgAccum) []string {
	return sortedKeys(m)
}
