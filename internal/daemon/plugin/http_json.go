package plugin

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	lua "github.com/yuin/gopher-lua"
)

const maxJSONDepth = 32

var errPostJSON = errors.New("invalid or oversized JSON table")

// payloadTable receives a bounded event object. Absent optional fields are
// omitted by the event encoder; no JSON null sentinel is needed in Lua.
func payloadTable(L *lua.LState, data []byte) (*lua.LTable, error) {
	if len(data) > notify.MaxBody {
		return nil, errPostJSON
	}
	obj := decodeJSONObject(data, maxJSONDepth)
	if obj == nil {
		return nil, errPostJSON
	}
	return jsonTable(L, obj)
}

// jsonTable makes a private Lua copy of a JSON object for an event or setup.
func jsonTable(L *lua.LState, obj map[string]any) (*lua.LTable, error) {
	// A plain empty Lua table encodes as {}. Remember arrays even if the
	// plugin removes their last element, without adding any enumerable keys.
	array := L.CreateTable(0, 1)
	array.RawSetString("__jsonArray", lua.LTrue)
	var convert func(any, int) lua.LValue
	convert = func(raw any, depth int) lua.LValue {
		if depth > maxJSONDepth {
			return nil
		}
		switch v := raw.(type) {
		case map[string]any:
			t := L.CreateTable(0, len(v))
			for _, key := range slices.Sorted(maps.Keys(v)) {
				x := convert(v[key], depth+1)
				if x == nil {
					return nil
				}
				t.RawSetString(key, x)
			}
			return t
		case []any:
			t := L.CreateTable(len(v), 0)
			t.Metatable = array
			for i, value := range v {
				x := convert(value, depth+1)
				if x == nil {
					return nil
				}
				t.RawSetInt(i+1, x)
			}
			return t
		case string:
			return lua.LString(v)
		case json.Number:
			n, err := v.Float64()
			if err != nil {
				return nil
			}
			return lua.LNumber(n)
		case bool:
			return lua.LBool(v)
		}
		return nil
	}
	t, ok := convert(obj, 0).(*lua.LTable)
	if !ok {
		return nil, errPostJSON
	}
	return t, nil
}

// Encode directly into a bounded buffer: expanding a graph of shared Lua
// tables into an intermediate Go tree could consume exponential memory.
func encodePostJSON(v lua.LValue) ([]byte, error) {
	t, ok := v.(*lua.LTable)
	if !ok {
		return nil, errPostJSON
	}
	e := postEncoder{tables: make(map[postTable][]byte)}
	if !e.value(t, 0) {
		return nil, errPostJSON
	}
	return e.body, nil
}

// Reuse a subtree only at the same nesting level: a deeper reference must
// still pass the depth check, which also bounds cycles.
type postTable struct {
	table *lua.LTable
	depth int
}

type postEncoder struct {
	body   []byte
	tables map[postTable][]byte
}

func (e *postEncoder) value(v lua.LValue, depth int) bool {
	if depth > maxJSONDepth || len(e.body) >= notify.MaxBody {
		return false
	}
	switch x := v.(type) {
	case *lua.LTable:
		cacheKey := postTable{x, depth}
		if encoded, seen := e.tables[cacheKey]; seen {
			if len(encoded) > notify.MaxBody-len(e.body) {
				return false
			}
			e.body = append(e.body, encoded...)
			return true
		}
		start := len(e.body)
		key, item := x.Next(lua.LNil)
		array := key == lua.LNumber(1)
		if mt, ok := x.Metatable.(*lua.LTable); ok && key == lua.LNil {
			array = mt.RawGetString("__jsonArray") == lua.LTrue
		}
		open, close := byte('{'), byte('}')
		if array {
			open, close = '[', ']'
		}
		e.body = append(e.body, open)
		for i := 1; key != lua.LNil; i++ {
			if i > 1 {
				e.body = append(e.body, ',')
			}
			if array {
				if key != lua.LNumber(i) {
					return false // sparse or mixed keys
				}
			} else {
				name, ok := key.(lua.LString)
				if !ok || !e.value(name, depth+1) {
					return false
				}
				e.body = append(e.body, ':')
			}
			if !e.value(item, depth+1) {
				return false
			}
			key, item = x.Next(key)
		}
		e.body = append(e.body, close)
		e.tables[cacheKey] = e.body[start:]
		return len(e.body) <= notify.MaxBody
	case lua.LString:
		if len(x) > notify.MaxBody-len(e.body) || !utf8.ValidString(string(x)) {
			return false
		}
	case lua.LNumber, lua.LBool:
	default:
		return false
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) > notify.MaxBody-len(e.body) {
		return false
	}
	e.body = append(e.body, b...)
	return true
}
