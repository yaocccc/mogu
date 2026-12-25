// Package archtest guards the dependency direction of the mogu module:
// the TUI is a pure client of the daemon, and the daemon contains no client
// code. It has only tests; it runs "go list" on the module.
package archtest

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

const module = "github.com/yaocccc/mogu"

// rule forbids packages in the dependency closure of every package matching
// From. Allow, when set, is an allow-list for mogu packages instead: any
// module package outside it (and outside From itself) is a violation.
type rule struct {
	From   string   // package path or "path/..." pattern
	Deny   []string // forbidden package paths; each also covers its subpackages
	Allow  []string // when non-nil: the only mogu packages the closure may contain
	Reason string
}

var driverRule = rule{From: module + "/internal/daemon/driver/...", Deny: []string{module + "/internal/daemon/catalog", "modernc.org/sqlite"},
	Reason: "the driver contract is independent of catalog storage"}

var sqliteRule = rule{Deny: []string{"modernc.org/sqlite"}, Reason: "SQLite belongs to the catalog and AGY read-only store, not other peers or clients"}

var rules = []rule{
	{From: "github.com/yaocccc/mogu/cmd/mogu", Deny: []string{"github.com/yaocccc/mogu/internal/daemon", "modernc.org/sqlite"},
		Reason: "the TUI binary is a pure client of mogud"},
	{From: "github.com/yaocccc/mogu/internal/tui/...", Deny: []string{"github.com/yaocccc/mogu/internal/daemon", "modernc.org/sqlite"},
		Reason: "the TUI talks to the daemon only through internal/client and internal/proto"},
	{From: "github.com/yaocccc/mogu/cmd/mogud", Deny: []string{"github.com/yaocccc/mogu/internal/tui", "github.com/yaocccc/mogu/internal/client", "charm.land/bubbletea"},
		Reason: "the daemon binary contains no client or terminal UI code"},
	{From: "github.com/yaocccc/mogu/internal/daemon/...", Deny: []string{"github.com/yaocccc/mogu/internal/tui", "github.com/yaocccc/mogu/internal/client", "charm.land/bubbletea"},
		Reason: "the daemon contains no client or terminal UI code"},
	{From: "github.com/yaocccc/mogu/internal/client", Deny: []string{"modernc.org/sqlite", "github.com/yaocccc/mogu/internal/tui", "github.com/yaocccc/mogu/internal/daemon", "charm.land/bubbletea"},
		Reason: "the client library is UI-independent so web/mobile ports can mirror it"},
	{From: "github.com/yaocccc/mogu/internal/view", Deny: []string{"modernc.org/sqlite"}, Allow: []string{},
		Reason: "view is plain display data shared by every side"},
	{From: "github.com/yaocccc/mogu/internal/proto", Deny: []string{"modernc.org/sqlite"}, Allow: []string{"github.com/yaocccc/mogu/internal/view"},
		Reason: "proto is the wire contract: data types over view only"},
	{From: "github.com/yaocccc/mogu/internal/endpoint", Allow: []string{"github.com/yaocccc/mogu/internal/proto", "github.com/yaocccc/mogu/internal/view", "github.com/yaocccc/mogu/internal/statefile"},
		Reason: "endpoint is shared by daemon and clients"},
	{From: module + "/internal/secure/...", Allow: []string{module + "/internal/proto", module + "/internal/view"}, Reason: "the encrypted transport is independent of clients, daemon and UI"},
	{From: module + "/internal/require", Allow: []string{}, Reason: "test assertions only depend on the standard library"},
	{From: module + "/internal/maputil", Allow: []string{}, Reason: "map helpers must stay independent of application packages"},
	{From: module + "/internal/filematch", Allow: []string{}, Reason: "@file ranking is shared by daemon and clients, so it depends on nothing of either"},
	{From: module + "/internal/tui/threads", Allow: []string{}, Reason: "thread ordering must stay independent of adapters and display backends"},
	{From: module + "/internal/statefile", Allow: []string{}, Reason: "state file operations must be independent of both clients and daemon"},
	{From: module + "/internal/version", Allow: []string{}, Reason: "the project version is shared by both commands and independent of application packages"},
	{From: daemonPath + "quota", Allow: []string{module + "/internal/statefile"}, Reason: "provider-independent cache code does not import a provider"},
	{From: daemonPath + "toolview", Allow: []string{module + "/internal/view", daemonPath + "backend/tooldefs"}, Reason: "resolved tool presentations need only immutable display data and declarations"},
	{From: daemonPath + "backend/tooldefs", Allow: []string{}, Reason: "embedded declarations cannot depend on an adapter"},
	driverRule,
	{From: daemonPath + "driver/contextdata", Allow: []string{}, Reason: "recorded context data and filtering need only the standard library"},
	{From: daemonPath + "backend/pi/native", Allow: []string{daemonPath + "driver/contextdata"}, Reason: "Pi transcript replay is independent of session storage and runtime"},
	{From: agyStorePath, Deny: []string{catalogPath, daemonPath + "execution", daemonPath + "backend/pi", daemonPath + "backend/codex", pluginPath}, Reason: "AGY read-only store must stay isolated from catalog, execution, plugins, and sibling backends"},
	{From: pluginPath + "/...", Allow: []string{}, Reason: "the Lua plugin host depends on no other mogu package; the daemon bridges it"},
	{From: mcpPath + "/...", Allow: []string{}, Reason: "the loopback MCP service depends on no other mogu package; the daemon bridges it"},
	{From: daemonPath + "backend/activity", Allow: []string{}, Reason: "shared JSONL activity readers are independent of adapters and daemon state"},
	{From: daemonPath + "backend/fsutil", Allow: []string{}, Reason: "shared root-safe file and digest helpers are independent of adapters and daemon state"},
	{From: daemonPath + "backend/procutil", Allow: []string{}, Reason: "shared process-group lifecycle helpers are independent of adapters and daemon state"},
	{From: module + "/internal/daemon/handoff", Allow: []string{}, Deny: []string{"modernc.org/sqlite"},
		Reason: "handoff selection and prefix verification are independent of adapters and storage"},
	{From: "github.com/yaocccc/mogu/examples/...", Allow: []string{},
		Reason: "examples show that a client needs only the protocol, not this module's packages"},
}

const (
	pluginPath   = module + "/internal/daemon/plugin"
	mcpPath      = module + "/internal/daemon/mcp"
	mcpSDKPath   = "github.com/modelcontextprotocol/go-sdk"
	luaPath      = "github.com/yuin/gopher-lua"
	sqlitePath   = "modernc.org/sqlite"
	catalogPath  = module + "/internal/daemon/catalog"
	agyStorePath = module + "/internal/daemon/backend/agy/store"
)

// directImportViolation guards direct edges: only the plugin host embeds
// Lua, only the daemon bridge imports the plugin host, only the loopback MCP
// subsystem embeds go-sdk, and only catalog plus the dedicated AGY read-only
// store package may directly import SQLite.
func directImportViolation(pkg, imp string) string {
	if covers(luaPath, imp) && !covers(pluginPath, pkg) {
		return "only " + pluginPath + " may import " + luaPath
	}
	if covers(pluginPath, imp) && !covers(pluginPath, pkg) && pkg != module+"/internal/daemon" {
		return "only " + module + "/internal/daemon bridges " + pluginPath
	}
	if covers(mcpSDKPath, imp) && !covers(mcpPath, pkg) {
		return "only " + mcpPath + " may import " + mcpSDKPath
	}
	if covers(sqlitePath, imp) && !covers(catalogPath, pkg) && !covers(agyStorePath, pkg) {
		return "only " + catalogPath + " and " + agyStorePath + " may directly import " + sqlitePath
	}
	return ""
}

// graph maps each package to its direct imports.
type graph map[string][]string

func covers(prefix, pkg string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

func matches(pattern, pkg string) bool {
	if base, ok := strings.CutSuffix(pattern, "/..."); ok {
		return covers(base, pkg)
	}
	return pkg == pattern
}

// forbidden reports why pkg may not appear in the closure of root under r,
// or "" when it may.
func (r rule) forbidden(root, pkg string) string {
	if pkg == root {
		return ""
	}
	for _, d := range r.Deny {
		if covers(d, pkg) {
			return "denied " + d
		}
	}
	if r.Allow != nil && covers(module, pkg) && !matches(r.From, pkg) {
		for _, a := range r.Allow {
			if covers(a, pkg) {
				return ""
			}
		}
		return "not in allow-list " + fmt.Sprint(r.Allow)
	}
	return ""
}

// violations walks the closure of root breadth first and returns, for every
// forbidden package, the shortest import chain that reaches it.
func violations(g graph, root string, r rule) []string {
	parent := map[string]string{root: ""}
	queue := []string{root}
	var out []string
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		if why := r.forbidden(root, pkg); why != "" {
			chain := []string{pkg}
			for p := parent[pkg]; p != ""; p = parent[p] {
				chain = append([]string{p}, chain...)
			}
			out = append(out, fmt.Sprintf("%s (%s) via %s", pkg, why, strings.Join(chain, " -> ")))
			continue // its own imports are reported through it
		}
		for _, imp := range g[pkg] {
			if _, seen := parent[imp]; !seen {
				parent[imp] = pkg
				queue = append(queue, imp)
			}
		}
	}
	return out
}

// load lists every module package with the import edges of its whole
// dependency closure. Test-only imports are not part of a binary and are
// excluded.
func load(t *testing.T) (graph, []string) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go command not available")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}{{range .Imports}} {{.}}{{end}}", "./...")
	cmd.Dir = root
	data, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go list: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("go list: %v", err)
	}
	g := graph{}
	var pkgs []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		g[fields[0]] = fields[1:]
		if covers(module, fields[0]) {
			pkgs = append(pkgs, fields[0])
		}
	}
	sort.Strings(pkgs)
	return g, pkgs
}

func TestDependencyDirection(t *testing.T) {
	g, pkgs := load(t)
	for _, pkg := range pkgs {
		if slices.Contains(g[pkg], module+"/internal/require") {
			t.Errorf("%s imports test assertions in production code", pkg)
		}
		if slices.Contains(g[pkg], module+"/internal/secure/securetest") {
			t.Errorf("%s imports the encrypted-transport test server in production code", pkg)
		}
		for _, imp := range g[pkg] {
			if why := directImportViolation(pkg, imp); why != "" {
				t.Errorf("%s imports %s: %s", pkg, imp, why)
			}
		}
		sqliteAllowed := covers(catalogPath, pkg) ||
			covers(module+"/internal/daemon/backend/agy", pkg) ||
			pkg == module+"/internal/daemon/backend" ||
			pkg == module+"/internal/daemon" ||
			pkg == module+"/cmd/mogud"
		if !sqliteAllowed {
			for _, v := range violations(g, pkg, sqliteRule) {
				t.Errorf("%s must not depend on %s\n  rule: %s", pkg, v, sqliteRule.Reason)
			}
		}
		// catalog is guarded as soon as its first package is added. Walk
		// transitive edges too, so wrapping a native adapter isn't a bypass.
		if neutralPackage(pkg) {
			for _, v := range violations(g, pkg, neutralRule) {
				t.Errorf("%s must not depend on %s\n  rule: %s", pkg, v, neutralRule.Reason)
			}
		}
	}
	for _, r := range rules {
		var roots []string
		for _, p := range pkgs {
			if matches(r.From, p) {
				roots = append(roots, p)
			}
		}
		if len(roots) == 0 {
			t.Errorf("rule %s matches no package; update the rule", r.From)
			continue
		}
		for _, root := range roots {
			for _, v := range violations(g, root, r) {
				t.Errorf("%s must not depend on %s\n  rule: %s", root, v, r.Reason)
			}
		}
	}
}

func TestDriverRejectsStorageThroughWrapper(t *testing.T) {
	root := module + "/internal/daemon/driver/drivertest"
	for _, dep := range []string{module + "/internal/daemon/catalog", "modernc.org/sqlite"} {
		g := graph{root: {"wrapper"}, "wrapper": {dep}}
		got := violations(g, root, driverRule)
		if !matches(driverRule.From, root) || len(got) != 1 || !strings.HasSuffix(got[0], root+" -> wrapper -> "+dep) {
			t.Errorf("driver closure should reject %s via wrapper; got %q", dep, got)
		}
	}
}

func TestPluginImportBoundary(t *testing.T) {
	for _, c := range []struct {
		pkg, imp string
		ok       bool
	}{
		{pluginPath, luaPath, true},
		{pluginPath + "/sub", luaPath + "/parse", true},
		{module + "/internal/daemon", pluginPath, true},
		{pluginPath + "/sub", pluginPath, true},
		{module + "/internal/daemon", luaPath, false},
		{module + "/internal/daemon/session", pluginPath, false},
		{module + "/cmd/mogud", pluginPath, false},
		{module + "/internal/daemon/pluginx", luaPath, false},
	} {
		if got := directImportViolation(c.pkg, c.imp) == ""; got != c.ok {
			t.Errorf("%s -> %s allowed=%v, want %v", c.pkg, c.imp, got, c.ok)
		}
	}
	r := rules[slices.IndexFunc(rules, func(r rule) bool { return r.From == pluginPath+"/..." })]
	g := graph{pluginPath: {"wrapper"}, "wrapper": {module + "/internal/proto"}}
	if got := violations(g, pluginPath, r); len(got) != 1 {
		t.Errorf("plugin closure should reject mogu packages via wrapper; got %q", got)
	}
}

func TestSQLiteImportBoundary(t *testing.T) {
	for _, c := range []struct {
		pkg, imp string
		ok       bool
	}{
		{catalogPath, sqlitePath, true},
		{agyStorePath, sqlitePath, true},
		{module + "/internal/daemon/backend/agy", sqlitePath, false},
		{module + "/internal/daemon/backend/pi", sqlitePath, false},
		{module + "/internal/daemon/backend/codex", sqlitePath, false},
		{module + "/internal/daemon", sqlitePath, false},
		{module + "/internal/daemon/driver", sqlitePath, false},
		{mcpPath + "/httpmcp", mcpSDKPath + "/mcp", true},
		{module + "/internal/daemon", mcpSDKPath + "/mcp", false},
		{module + "/internal/daemon/backend/pi", mcpSDKPath + "/mcp", false},
	} {
		if got := directImportViolation(c.pkg, c.imp) == ""; got != c.ok {
			t.Errorf("%s -> %s allowed=%v, want %v", c.pkg, c.imp, got, c.ok)
		}
	}
}

// TestViolationsDetected proves the checker reports forbidden packages,
// including transitive ones, with the chain that starts at the root.
func TestViolationsDetected(t *testing.T) {
	g := graph{
		"github.com/yaocccc/mogu/cmd/mogud":                     {"github.com/yaocccc/mogu/internal/daemon", "fmt"},
		"github.com/yaocccc/mogu/internal/daemon":               {"github.com/yaocccc/mogu/internal/daemon/runtime", "github.com/yaocccc/mogu/internal/proto"},
		"github.com/yaocccc/mogu/internal/daemon/runtime":       {"github.com/yaocccc/mogu/internal/client"},
		"github.com/yaocccc/mogu/internal/client":               {"github.com/yaocccc/mogu/internal/proto"},
		"github.com/yaocccc/mogu/internal/proto":                {"github.com/yaocccc/mogu/internal/view", "github.com/yaocccc/mogu/internal/endpoint"},
		"github.com/yaocccc/mogu/internal/view":                 {},
		"github.com/yaocccc/mogu/internal/endpoint":             {},
		"github.com/yaocccc/mogu/internal/tuix":                 {},
		"charm.land/bubbletea/v2":                               {},
		"github.com/yaocccc/mogu/internal/daemon/session":       {"charm.land/bubbletea/v2"},
		"github.com/yaocccc/mogu/internal/daemon/runtime/extra": {},
	}
	g["github.com/yaocccc/mogu/internal/daemon"] = append(g["github.com/yaocccc/mogu/internal/daemon"], "github.com/yaocccc/mogu/internal/daemon/session", "github.com/yaocccc/mogu/internal/tuix")

	got := violations(g, "github.com/yaocccc/mogu/cmd/mogud", rules[2])
	want := []string{
		"github.com/yaocccc/mogu/internal/client (denied github.com/yaocccc/mogu/internal/client) via github.com/yaocccc/mogu/cmd/mogud -> github.com/yaocccc/mogu/internal/daemon -> github.com/yaocccc/mogu/internal/daemon/runtime -> github.com/yaocccc/mogu/internal/client",
		"charm.land/bubbletea/v2 (denied charm.land/bubbletea) via github.com/yaocccc/mogu/cmd/mogud -> github.com/yaocccc/mogu/internal/daemon -> github.com/yaocccc/mogu/internal/daemon/session -> charm.land/bubbletea/v2",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("violations:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Allow-list: proto may reach view but not endpoint.
	var proto rule
	for _, r := range rules {
		if r.From == "github.com/yaocccc/mogu/internal/proto" {
			proto = r
		}
	}
	got = violations(g, "github.com/yaocccc/mogu/internal/proto", proto)
	if len(got) != 1 || !strings.HasPrefix(got[0], "github.com/yaocccc/mogu/internal/endpoint (not in allow-list") {
		t.Fatalf("allow-list violations = %q", got)
	}

	// Prefixes are path components: internal/tuix is not internal/tui.
	if covers("github.com/yaocccc/mogu/internal/tui", "github.com/yaocccc/mogu/internal/tuix") || !covers("github.com/yaocccc/mogu/internal/tui", "github.com/yaocccc/mogu/internal/tui/render") {
		t.Fatal("covers must match whole path components")
	}
}
