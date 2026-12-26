package plugin

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/require"
	lua "github.com/yuin/gopher-lua"
)

func TestHTTPJSONPayload(t *testing.T) {
	t.Parallel()
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer L.Close()
	body := []byte(`{"session":{},"questions":[{"question":"选一个","options":["X","Y"],"multiSelect":false},{"options":[]}],"timestamp":1753222234567}`)
	event, err := payloadTable(L, body)
	require.NoError(t, err)
	encoded, err := encodePostJSON(event)
	var got, want any
	require.Thatf(t, err == nil && json.Unmarshal(body, &want) == nil && json.Unmarshal(encoded, &got) == nil && reflect.DeepEqual(got, want), "event round trip: %s (%v)", encoded, err)
	question := event.RawGetString("questions").(*lua.LTable).RawGetInt(1).(*lua.LTable)
	out := L.NewTable()
	out.RawSetString("text", question.RawGetString("question"))
	custom, err := encodePostJSON(out)
	require.Thatf(t, err == nil && string(custom) == `{"text":"选一个"}`, "custom JSON: %s (%v)", custom, err)
	for _, data := range []string{`[]`, `null`, `{`, `{"field":null}`, strings.Repeat(" ", notify.MaxBody) + `{}`} {
		if _, err := payloadTable(L, []byte(data)); err == nil {
			t.Fatal("invalid event accepted")
		}
	}
}

func TestHTTPJSONBounds(t *testing.T) {
	t.Parallel()
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer L.Close()
	reject := func(v lua.LValue) {
		t.Helper()
		if _, err := encodePostJSON(v); err == nil {
			t.Fatal("invalid JSON table accepted")
		}
	}
	reject(lua.LString("not a table"))
	for _, key := range []lua.LValue{lua.LNumber(0), lua.LNumber(2), lua.LNumber(-1), lua.LTrue, L.NewTable()} {
		table := L.NewTable()
		table.RawSet(key, lua.LTrue)
		reject(table)
	}
	table := L.NewTable()
	table.RawSetInt(1, lua.LTrue)
	table.RawSetString("k", lua.LTrue)
	reject(table)
	table.RawSetInt(1, lua.LNil)
	for _, value := range []lua.LValue{table, lua.LNumber(math.NaN()), lua.LNumber(math.Inf(1)), lua.LString("\xff"), lua.LString(strings.Repeat("\n", notify.MaxBody))} {
		table.RawSetString("k", value)
		reject(table)
	}
	text := strings.Repeat("x", notify.MaxBody-len(`{"k":""}`))
	table.RawSetString("k", lua.LString(text))
	body, err := encodePostJSON(table)
	require.Thatf(t, err == nil && len(body) == notify.MaxBody, "exact size: %d (%v)", len(body), err)
	table.RawSetString("k", lua.LString(text+"x"))
	reject(table)

	deep, shared := L.NewTable(), L.NewTable()
	for range maxJSONDepth - 1 {
		d, s := L.NewTable(), L.NewTable()
		d.RawSetInt(1, deep)
		s.RawSetInt(1, shared)
		s.RawSetInt(2, shared)
		deep, shared = d, s
	}
	reject(shared) // exponential expansion at a legal depth
	root, wrap := L.NewTable(), L.NewTable()
	root.RawSetInt(1, deep)
	_, err = encodePostJSON(root)
	require.NoError(t, err)
	wrap.RawSetInt(1, deep)
	root.RawSetInt(2, wrap)
	reject(root) // same table, now referenced one level too deep
}

func TestHTTPJSONDeterministicOrder(t *testing.T) {
	t.Parallel()
	L := lua.NewState(lua.Options{SkipOpenLibs: true})
	defer L.Close()
	obj := map[string]any{
		"zeta": "last", "alpha": "first", "mid": json.Number("42"), "beta": true,
		"nested": map[string]any{"y": "2", "x": "1", "z": "3", "a": "0"},
	}
	const want = `{"alpha":"first","beta":true,"mid":42,"nested":{"a":"0","x":"1","y":"2","z":"3"},"zeta":"last"}`
	for range 30 {
		tbl, err := jsonTable(L, obj)
		require.NoError(t, err)
		got, err := encodePostJSON(tbl)
		require.Thatf(t, err == nil && string(got) == want, "got %s (%v), want %s", got, err, want)
	}
}
