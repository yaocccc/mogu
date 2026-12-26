package proto

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestWebProtocolTypesUpToDate ensures web/src/protocol/types.generated.ts is
// byte-for-byte in sync with internal/proto/{proto,routes}.go and internal/view/*.go.
// Regenerate with: go generate ./internal/proto
func TestWebProtocolTypesUpToDate(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	want, err := generateProtocolTS(root)
	if err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(root, "web", "src", "protocol", "types.generated.ts")
	if os.Getenv("UPDATE_PROTOCOL_TS") == "1" {
		if err := os.WriteFile(outPath, want, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read %s: %v (run: go generate ./internal/proto)", outPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("web/src/protocol/types.generated.ts is out of date; run: go generate ./internal/proto")
	}
}

type tsConstEntry struct {
	Key   string
	Value string
}

type tsField struct {
	JSONName string
	Type     string
	Optional bool
}

type tsStruct struct {
	Name     string
	Embedded []string
	Fields   []tsField
}

var tsFieldTypeOverrides = map[string]string{
	"PluginWidget.kind":       "'card' | 'meter' | 'sidebar' | 'summary'",
	"PluginSpan.tone":         "'default' | 'muted' | 'dim' | 'accent' | 'success' | 'warning' | 'danger'",
	"PluginFooter.variant":    "'compact' | 'minimal'",
	"PluginFooter.popover":    "'hover' | 'click' | 'none'",
	"PluginMeterCard.variant": "'bars' | 'compact'",
	"PluginMeterCard.popover": "'hover' | 'click' | 'none'",
	"PluginView.container":    "'modal' | 'inspector'",
	"SubmitParams.intent":     "'next' | 'steer'",
	"DisplayBlock.kind":       "'line' | 'field' | 'heading' | 'text' | 'markdown' | 'code' | 'output' | 'list' | 'section' | 'meter' | 'table' | 'tabs' | 'button'",
	"ItemsPatch.items":        "Item[] | null",
	"Dialog.method":           "'select' | 'confirm' | 'input' | 'editor' | string",
	"Widget.placement":        "'aboveEditor' | 'belowEditor' | string",
	"Command.source":          "'extension' | 'prompt' | 'skill' | string",
	"Notify.level":            "'info' | 'warning' | 'error' | string",
	"Item.role":               "'user' | 'assistant' | 'thinking' | 'tool' | 'bash' | 'compaction' | 'custom' | string",
}

// Requests name a session by file or logical ID (absent file reads as empty),
// and unpaged daemons may omit SessionsListResult.total.
var tsFieldOptionalOverrides = map[string]bool{
	"SessionOpenParams.file":    true,
	"SessionsDeleteParams.file": true,
	"SessionsRenameParams.file": true,
	"SessionsListResult.total":  true,
}

func generateProtocolTS(root string) ([]byte, error) {
	files := []string{
		filepath.Join(root, "internal", "proto", "proto.go"),
		filepath.Join(root, "internal", "proto", "routes.go"),
	}
	viewDir := filepath.Join(root, "internal", "view")
	entries, err := os.ReadDir(viewDir)
	if err != nil {
		return nil, err
	}
	var viewFiles []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			viewFiles = append(viewFiles, filepath.Join(viewDir, name))
		}
	}
	sort.Strings(viewFiles)
	files = append(files, viewFiles...)

	fset := token.NewFileSet()
	scalars := map[string]string{}
	topConsts := map[string]string{}
	constGroups := []struct {
		prefix   string
		tsName   string
		typeName string
		items    []tsConstEntry
	}{
		{prefix: "Method", tsName: "Methods", typeName: "Method"},
		{prefix: "Event", tsName: "Events", typeName: "EventName"},
		{prefix: "Code", tsName: "Codes", typeName: "Code"},
		{prefix: "Phase", tsName: "Phases", typeName: "Phase"},
		{prefix: "Status", tsName: "Statuses", typeName: "Status"},
		{prefix: "Fork", tsName: "ForkReasons"},
		{prefix: "Handoff", tsName: "HandoffReasons"},
		{prefix: "Notice", tsName: "NoticeCodes"},
	}

	var parsed []*ast.File
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		parsed = append(parsed, f)
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if id, ok := s.Type.(*ast.Ident); ok {
						scalars[s.Name.Name] = id.Name
					}
				case *ast.ValueSpec:
					if gd.Tok != token.CONST {
						continue
					}
					for i, name := range s.Names {
						if i >= len(s.Values) {
							continue
						}
						lit, ok := s.Values[i].(*ast.BasicLit)
						if !ok {
							continue
						}
						switch name.Name {
						case "Version", "DefaultListen", "WSPath", "HealthPath":
							topConsts[name.Name] = lit.Value
						}
						if lit.Kind != token.STRING {
							continue
						}
						val, err := strconv.Unquote(lit.Value)
						if err != nil {
							return nil, fmt.Errorf("unquote %s: %w", name.Name, err)
						}
						for gi := range constGroups {
							if rest, ok := strings.CutPrefix(name.Name, constGroups[gi].prefix); ok && rest != "" {
								constGroups[gi].items = append(constGroups[gi].items, tsConstEntry{Key: rest, Value: val})
								break
							}
						}
					}
				}
			}
		}
	}

	var structs []tsStruct
	structNames := map[string]bool{}
	for _, f := range parsed {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ast.IsExported(ts.Name.Name) {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				item := tsStruct{Name: ts.Name.Name}
				for _, field := range st.Fields.List {
					if len(field.Names) == 0 {
						emb, err := embeddedName(field.Type)
						if err != nil {
							return nil, fmt.Errorf("%s: %w", ts.Name.Name, err)
						}
						item.Embedded = append(item.Embedded, emb)
						continue
					}
					if !ast.IsExported(field.Names[0].Name) {
						continue
					}
					if field.Tag == nil {
						return nil, fmt.Errorf("%s.%s: missing json tag", ts.Name.Name, field.Names[0].Name)
					}
					rawTag, err := strconv.Unquote(field.Tag.Value)
					if err != nil {
						return nil, fmt.Errorf("%s.%s: %w", ts.Name.Name, field.Names[0].Name, err)
					}
					tag := reflect.StructTag(rawTag).Get("json")
					if tag == "-" {
						continue
					}
					parts := strings.Split(tag, ",")
					jsonName := parts[0]
					if jsonName == "" {
						return nil, fmt.Errorf("%s.%s: empty json field name", ts.Name.Name, field.Names[0].Name)
					}
					optional := false
					for _, opt := range parts[1:] {
						switch opt {
						case "omitempty", "omitzero":
							optional = true
						default:
							return nil, fmt.Errorf("%s.%s: unsupported json tag option %q", ts.Name.Name, field.Names[0].Name, opt)
						}
					}
					key := ts.Name.Name + "." + jsonName
					if tsFieldOptionalOverrides[key] {
						optional = true
					}
					typ, ok := tsFieldTypeOverrides[key]
					if !ok {
						typ, err = goExprToTS(field.Type)
						if err != nil {
							return nil, fmt.Errorf("%s.%s: %w", ts.Name.Name, field.Names[0].Name, err)
						}
					}
					item.Fields = append(item.Fields, tsField{
						JSONName: jsonName,
						Type:     typ,
						Optional: optional,
					})
				}
				structs = append(structs, item)
				structNames[item.Name] = true
			}
		}
	}

	for _, st := range structs {
		for _, emb := range st.Embedded {
			if !structNames[emb] {
				return nil, fmt.Errorf("%s: unknown embedded struct %s", st.Name, emb)
			}
		}
	}

	var buf bytes.Buffer
	buf.WriteString("// Code generated by `go generate ./internal/proto`; DO NOT EDIT.\n")
	buf.WriteString("// Source of truth: internal/proto/{proto,routes}.go and internal/view/*.go.\n\n")
	buf.WriteString("export type JSONValue = unknown\n\n")
	for _, item := range []struct{ goName, tsName string }{
		{"Version", "PROTOCOL_VERSION"},
		{"DefaultListen", "DEFAULT_LISTEN"},
		{"WSPath", "WS_PATH"},
		{"HealthPath", "HEALTH_PATH"},
	} {
		val, ok := topConsts[item.goName]
		if !ok {
			return nil, fmt.Errorf("missing constant %s", item.goName)
		}
		if strings.HasPrefix(val, "\"") {
			u, _ := strconv.Unquote(val)
			fmt.Fprintf(&buf, "export const %s = '%s'\n", item.tsName, u)
		} else {
			fmt.Fprintf(&buf, "export const %s = %s\n", item.tsName, val)
		}
	}

	for _, g := range constGroups {
		fmt.Fprintf(&buf, "\nexport const %s = {\n", g.tsName)
		for _, it := range g.items {
			fmt.Fprintf(&buf, "  %s: '%s',\n", it.Key, it.Value)
		}
		buf.WriteString("} as const\n")
		if g.typeName != "" {
			fmt.Fprintf(&buf, "export type %s = (typeof %s)[keyof typeof %s]\n", g.typeName, g.tsName, g.tsName)
		}
	}

	for _, st := range structs {
		buf.WriteString("\nexport interface " + st.Name)
		if len(st.Embedded) > 0 {
			buf.WriteString(" extends " + strings.Join(st.Embedded, ", "))
		}
		buf.WriteString(" {\n")
		for _, f := range st.Fields {
			opt := ""
			if f.Optional {
				opt = "?"
			}
			fmt.Fprintf(&buf, "  %s%s: %s\n", f.JSONName, opt, f.Type)
		}
		buf.WriteString("}\n")
	}

	_ = scalars
	return buf.Bytes(), nil
}

func embeddedName(expr ast.Expr) (string, error) {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name, nil
	case *ast.SelectorExpr:
		return e.Sel.Name, nil
	default:
		return "", fmt.Errorf("unsupported embedded type %T", expr)
	}
}

func goExprToTS(expr ast.Expr) (string, error) {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return goExprToTS(e.X)
	case *ast.ArrayType:
		if id, ok := e.Elt.(*ast.Ident); ok && e.Len == nil && id.Name == "byte" {
			return "string", nil
		}
		elem, err := goExprToTS(e.Elt)
		if err != nil {
			return "", err
		}
		if e.Len != nil {
			if lit, ok := e.Len.(*ast.BasicLit); ok && lit.Kind == token.INT {
				n, err := strconv.Atoi(lit.Value)
				if err == nil && n > 0 && n <= 8 {
					parts := make([]string, n)
					for i := range parts {
						parts[i] = elem
					}
					return "[" + strings.Join(parts, ", ") + "]", nil
				}
			}
		}
		return elem + "[]", nil
	case *ast.MapType:
		k, ok := e.Key.(*ast.Ident)
		if !ok || k.Name != "string" {
			return "", fmt.Errorf("unsupported map key %T", e.Key)
		}
		v, err := goExprToTS(e.Value)
		if err != nil {
			return "", err
		}
		return "Record<string, " + v + ">", nil
	case *ast.SelectorExpr:
		pkg, ok := e.X.(*ast.Ident)
		if !ok {
			return "", fmt.Errorf("unsupported selector %T", e.X)
		}
		name := pkg.Name + "." + e.Sel.Name
		switch name {
		case "time.Time":
			return "string", nil
		case "json.RawMessage":
			return "JSONValue", nil
		default:
			return e.Sel.Name, nil
		}
	case *ast.Ident:
		switch e.Name {
		case "string":
			return "string", nil
		case "bool":
			return "boolean", nil
		case "int", "int8", "int16", "int32", "int64",
			"uint", "uint8", "uint16", "uint32", "uint64",
			"float32", "float64":
			return "number", nil
		default:
			return e.Name, nil
		}
	default:
		return "", fmt.Errorf("unsupported Go type %T", expr)
	}
}
