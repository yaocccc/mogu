package plugin

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	lua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/ast"
	"github.com/yuin/gopher-lua/parse"
)

var validVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z.+_-]{0,47}$`)

// Never give a catalog VM libraries, host data, APIs or a live VM's globals.
// A failed read contributes no fields, not even a partially validated name.
func catalogMetadata(ctx context.Context, id string, src []byte) Info {
	v := vm{id: id, L: lua.NewState(lua.Options{SkipOpenLibs: true})}
	defer v.L.Close()
	err := v.execute(ctx, func() error {
		_, err := v.readSpec(src)
		return err
	})
	if err != nil {
		return Info{}
	}
	return v.meta
}

// Both discovery and activation evaluate the same declarations before opening
// any libraries. Only activation supplies mogu and invokes the returned hooks.
func (v *vm) readSpec(src []byte) (*lua.LFunction, error) {
	chunk, err := parse.Parse(bytes.NewReader(src), v.id)
	if err != nil {
		return nil, errCompile
	}
	for _, stmt := range chunk {
		if !declaration(stmt) {
			return nil, errors.New("plugin top level must contain only declarations; move initialization to onLoad")
		}
	}
	proto, err := lua.Compile(chunk, v.id)
	if err != nil {
		return nil, errCompile
	}
	if err := v.call(v.L.NewFunctionFromProto(proto), 1); err != nil {
		return nil, err
	}
	spec, ok := v.L.Get(-1).(*lua.LTable)
	if !ok {
		return nil, errors.New("plugin must return a table")
	}
	for key, _ := spec.Next(lua.LNil); key != lua.LNil; key, _ = spec.Next(key) {
		switch key {
		case lua.LString("id"), lua.LString("name"), lua.LString("description"), lua.LString("descriptionZh"),
			lua.LString("version"), lua.LString("onLoad"), lua.LString("onUnload"):
		default:
			return nil, errors.New("invalid plugin declaration")
		}
	}
	if spec.RawGetString("id") != lua.LString(v.id) {
		return nil, errors.New("plugin ID mismatch")
	}
	v.meta.Name = v.id
	for _, field := range []struct {
		key string
		dst *string
		max int
	}{
		{"description", &v.meta.Description, 512},
		{"descriptionZh", &v.meta.DescriptionZh, 512},
		{"name", &v.meta.Name, 96},
		{"version", &v.meta.Version, 48},
	} {
		raw := spec.RawGetString(field.key)
		if raw == lua.LNil && field.key != "description" {
			continue
		}
		value, ok := raw.(lua.LString)
		s := string(value)
		if !ok || !validText(s, field.max) || strings.TrimSpace(s) == "" ||
			strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 ||
			(field.key == "version" && !validVersion.MatchString(s)) {
			return nil, errors.New("invalid plugin " + field.key)
		}
		*field.dst = s
	}
	v.onUnload, err = optionalHook(spec, "onUnload")
	if err != nil {
		return nil, err
	}
	return optionalHook(spec, "onLoad")
}

func optionalHook(spec *lua.LTable, key string) (*lua.LFunction, error) {
	raw := spec.RawGetString(key)
	if raw == lua.LNil {
		return nil, nil
	}
	fn, ok := raw.(*lua.LFunction)
	if !ok {
		return nil, errors.New("invalid " + key + " function")
	}
	return fn, nil
}

// A deadline cannot stop a single huge allocation. Keep top-level work
// proportional to source size: no calls, loops, repeated string doubling or
// sparse array expansion. Function bodies are compiled, not run here. This
// guards against accidents, not a security sandbox for untrusted Lua.
func declaration(stmt ast.Stmt) bool {
	var exprs []ast.Expr
	switch s := stmt.(type) {
	case *ast.LocalAssignStmt:
		exprs = s.Exprs
	case *ast.ReturnStmt:
		exprs = s.Exprs
	default:
		return false
	}
	for _, e := range exprs {
		if !declarationValue(e) {
			return false
		}
	}
	return true
}

func declarationValue(expr ast.Expr) bool {
	switch e := expr.(type) {
	case ast.ConstExpr, *ast.IdentExpr, *ast.FunctionExpr:
		return true
	case *ast.StringConcatOpExpr:
		_, left := e.Lhs.(*ast.StringExpr)
		_, right := e.Rhs.(*ast.StringExpr)
		return left && right
	case *ast.TableExpr:
		for _, field := range e.Fields {
			switch k := field.Key.(type) {
			case nil, *ast.StringExpr:
			case *ast.NumberExpr:
				// Allow byte lookup tables without allocating a large dense prefix.
				if _, err := strconv.ParseUint(k.Value, 0, 8); err != nil {
					return false
				}
			default:
				return false
			}
			if !declarationValue(field.Value) {
				return false
			}
		}
		return true
	}
	return false
}
