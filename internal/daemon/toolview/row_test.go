package toolview_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

const rowView = `{"driver":["pi"],"tool":"inspect","card":{"blocks":[{"kind":"list","each":"details.items","row":{%s}}]}}`

func rowDisplay(t *testing.T, row, details string) *view.ToolDisplay {
	t.Helper()
	r := toolview.New(compile(t, "tools", fmt.Sprintf(rowView, row)))
	return r.Display("pi", view.Item{ToolName: "inspect", Details: json.RawMessage(details)})
}

func TestToolViewRowMarkerHint(t *testing.T) {
	row := `"spans":{"path":".name"},
	  "marker":[{"path":".status","map":{"ok":{"text":"✓","tone":"success","bold":true}}},{"elapsed":{"from":".start"}}],
	  "markerLabel":[{"path":".status","map":{"ok":"Done"}},{"path":".label"}],
	  "hint":[{"path":".a","italic":true}," ",{"path":".b"},{"elapsed":{"from":".start"}}]`
	d := rowDisplay(t, row, `{"items":[
	  {"name":"one","status":"ok","label":" \u001b[31mok\u001b[0m","a":"x","b":"y","start":5},
	  {"name":"two","status":"ok","start":5},
	  {"name":"three","label":"orphan","a":"x"}]}`)
	if d == nil {
		t.Fatal("no display")
	}
	rows := d.Blocks[0].Rows
	want := view.DisplayRow{
		Spans:       []view.PluginSpan{{Text: "one"}},
		Marker:      []view.PluginSpan{{Text: "✓", Tone: "success", Bold: true}},
		MarkerLabel: "Done ok",
		Hint:        []view.PluginSpan{{Text: "x", Italic: true}, {Text: " "}, {Text: "y"}},
	}
	if !reflect.DeepEqual(rows[0], want) {
		t.Fatalf("styled row %+v", rows[0])
	}
	// Elapsed inside presentation fields must not claim the row timer.
	if rows[1].Timer != nil || rows[1].Hint != nil || rows[1].MarkerLabel != "Done" {
		t.Fatalf("blank hint or timer leak %+v", rows[1])
	}
	// A lone value keeps its trailing literal separator; only blank output is dropped.
	if rows[2].Marker != nil || rows[2].MarkerLabel != "" || !reflect.DeepEqual(rows[2].Hint, []view.PluginSpan{{Text: "x", Italic: true}, {Text: " "}}) {
		t.Fatalf("label without marker %+v", rows[2])
	}

	// Rows without the new fields keep their previous wire form.
	d = rowDisplay(t, `"spans":{"path":".name"},"hint":" "`, `{"items":[{"name":"n"}]}`)
	data, _ := json.Marshal(d.Blocks[0].Rows)
	if string(data) != `[{"spans":[{"text":"n"}]}]` {
		t.Fatalf("legacy wire %s", data)
	}
}

func TestToolViewRowMarkerHintRejected(t *testing.T) {
	for _, row := range []string{`"marker_label":"x"`, `"hints":"x"`, `"marker":{"bad":1}`, `"hint":{"path":"text"}`, `"markerLabel":{"text":"x","tone":"red"}`} {
		if _, err := toolview.Compile("tools", []byte(fmt.Sprintf(rowView, row))); err == nil {
			t.Errorf("accepted %s", row)
		}
	}
}

func TestToolViewTokensKAndDimTone(t *testing.T) {
	row := `"spans":[{"text":"◇","tone":"dim"},{"path":".n","format":"tokens_k","default":"–"},"|",{"path":".n","format":"tokens"}]`
	d := rowDisplay(t, row, `{"items":[{"n":0},{"n":1},{"n":499},{"n":500},{"n":650},{"n":2400},{"n":2500},{"n":1234567},{"n":-1},{"n":"x"}]}`)
	if d == nil {
		t.Fatal("no display")
	}
	want := []string{"0K|0", "<1K|1", "<1K|499", "1K|500", "1K|650", "2K|2.4k", "3K|2.5k", "1235K|1.2M", "–|", "–|"}
	for i, row := range d.Blocks[0].Rows {
		if row.Spans[0] != (view.PluginSpan{Text: "◇", Tone: "dim"}) {
			t.Fatalf("dim tone %+v", row.Spans[0])
		}
		var got strings.Builder
		for _, s := range row.Spans[1:] {
			got.WriteString(s.Text)
		}
		if got.String() != want[i] {
			t.Errorf("row %d = %q, want %q", i, got.String(), want[i])
		}
	}
	for _, bad := range []string{`"spans":{"text":"x","tone":"dimmer"}`, `"spans":{"path":".n","format":"tokens_m"}`} {
		if _, err := toolview.Compile("tools", []byte(fmt.Sprintf(rowView, bad))); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestToolViewRowMarkerHintBudget(t *testing.T) {
	big := `{"items":[{"h":"` + strings.Repeat("x", 9000) + `"}]}`
	if rowDisplay(t, `"spans":"r","hint":{"path":".h"}`, big) != nil {
		t.Fatal("oversize hint exceeded card limit")
	}
	if rowDisplay(t, `"spans":"r","marker":"m","markerLabel":{"path":".h"}`, big) != nil {
		t.Fatal("oversize marker label exceeded card limit")
	}
	many := `{"items":[{}` + strings.Repeat(",{ }", 4999) + `]}`
	if rowDisplay(t, `"spans":"r","hint":{"count":"details.items","where":{"path":".id","exists":false}}`, many) != nil {
		t.Fatal("repeated counts in hint exceeded work budget")
	}
}
