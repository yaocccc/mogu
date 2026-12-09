// Ported from pi-goui internal/extensions/toolrender/detail/obs_recall.go.

package detail

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

func (v *Renderer) ObsRecall(item view.Item, args, details map[string]any) {
	v.Heading(v.L("Stored observation"))
	// Remove only a byte-for-byte matching generated header; never search or
	// trim the excerpt itself, whose whitespace and trailing lines are data.
	text := item.Text
	id, idOK := details["id"].(string)
	eof, eofOK := details["eof"].(bool)
	numeric := true
	for _, key := range []string{"offset", "nextOffset", "bytes", "lines"} {
		if _, ok := details[key].(json.Number); !ok {
			numeric = false
		}
	}
	if idOK && eofOK && numeric {
		header := fmt.Sprintf("[obs_recall id=%s offset=%s next_offset=%s eof=%t]\n[chunk_bytes=%s chunk_lines=%s; use next_offset to continue]\n",
			id, details["offset"], details["nextOffset"], eof, details["bytes"], details["lines"])
		text = strings.TrimPrefix(text, header)
	}
	params := copyMap(args)
	for _, key := range []string{"id", "offset"} {
		if value, ok := details[key]; ok && reflect.DeepEqual(value, params[key]) {
			delete(params, key)
		}
	}
	if len(params) > 0 {
		v.Heading(v.L("Request"))
		v.Value(params, "")
	}
	for _, field := range []struct{ key, label string }{
		{"id", "Observation ID"}, {"offset", "Byte offset"},
		{"bytes", "Chunk bytes"}, {"lines", "Chunk lines"},
		{"nextOffset", "Next byte offset"},
	} {
		v.Field(details, field.key, v.L(field.label))
	}
	if eofOK {
		if eof {
			v.Line(v.L("✓ End of observation"), v.Theme.Success)
		} else {
			v.Line(v.L("→ More available · continue at next byte offset"), v.Theme.Muted)
		}
		delete(details, "eof")
	}
	if text != "" {
		v.Heading(v.L("Excerpt"))
		v.Line(text, v.Theme.Text)
	} else if item.HasResult {
		v.Line(v.L("(empty excerpt)"), v.Theme.Muted)
	} else if item.Running {
		v.Line(v.L("● Reading stored observation"), v.Theme.Warning)
	} else {
		v.Line(v.L("No excerpt recorded"), v.Theme.Muted)
	}
}
