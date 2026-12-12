package tooldetail

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/render/tooldata"
	"github.com/yaocccc/mogu/internal/view"
)

func (v *renderer) line(text, color string) {
	v.rows = append(v.rows, v.hooks.Line(text, color, v.width)...)
}

func (v *renderer) heading(text string) { v.line(text, v.theme.Accent) }

// tr selects Mogu-owned inspector copy; tool data is never translated.
func (v *renderer) tr(en, zh string) string { return v.theme.Language.Text(en, zh) }
func (v *renderer) code(source, path, language string, start int) {
	v.rows = append(v.rows, v.hooks.CodeRows(source, path, language, start, v.width, v.theme)...)
}
func (v *renderer) output(text string) {
	if text != "" {
		v.heading(v.tr("Output", "输出"))
		v.line(text, v.theme.Text)
	}
}

// Unknown fields stay visible, recursively, with no row/depth/array caps.
// Generic parameters and output keep JSON primitive spellings and put
// multiline strings on their own rows; extension views use localized scalars.
func (v *renderer) value(value any, indent string) {
	v.fields(value, indent, false, "")
}

func (v *renderer) fields(value any, indent string, raw bool, override string) {
	// Synthetic indentation must not fill a narrow row by itself.
	indent = indent[:min(len(indent), max(0, v.width-8))]
	line := func(s, color string) { v.line(s, cmp.Or(override, color)) }
	field := func(child any, label, prefix, color string) {
		switch child.(type) {
		case map[string]any, []any:
			line(indent+label, color)
			v.fields(child, indent+"  ", raw, override)
		default:
			if !raw {
				line(indent+prefix+v.scalar(child), v.theme.Text)
				return
			}
			text, c := v.genericScalar(child)
			if strings.Contains(text, "\n") {
				line(indent+label, v.theme.Muted)
				line(text, c)
			} else {
				line(indent+prefix+text, c)
			}
		}
	}
	switch x := value.(type) {
	case map[string]any:
		if len(x) == 0 {
			line(indent+"{}", v.theme.Muted)
		}
		for _, key := range tooldata.Keys(x) {
			field(x[key], key, key+": ", v.theme.Accent)
		}
	case []any:
		if len(x) == 0 {
			line(indent+"[]", v.theme.Muted)
		}
		for i, child := range x {
			field(child, fmt.Sprintf("#%d", i+1), "• ", v.theme.Muted)
		}
	default:
		if raw {
			line(v.genericScalar(x))
		} else {
			line(indent+v.scalar(x), v.theme.Text)
		}
	}
}

func (v *renderer) field(m map[string]any, key, label string) {
	if value, ok := m[key]; ok {
		v.heading(label)
		v.value(value, "")
		delete(m, key)
	}
}

var copyMap = tooldata.CopyMap
var decodeJSON = tooldata.DecodeJSON
var decodeMap = tooldata.DecodeMap
var stringField = tooldata.StringField
var intField = tooldata.IntField
var toolName = tooldata.ToolName

func (v *renderer) scalar(value any) string {
	return tooldata.Scalar(value, v.hooks.Clean, v.tr("yes", "是"), v.tr("no", "否"))
}

// Invocation parameters already shown as source are omitted exactly once.
func (v *renderer) parameters(args map[string]any, source string, keys ...string) {
	params := copyMap(args)
	for _, key := range keys {
		if value, ok := params[key].(string); ok && value == source {
			delete(params, key)
			break
		}
	}
	if len(params) > 0 {
		v.line(v.tr("Parameters", "参数"), v.theme.Muted)
		v.value(params, "")
	}
}

func (v *renderer) commandOutput(item view.Item, output string) {
	switch {
	case output != "":
		v.output(output)
	case item.Running || !item.HasResult:
		v.line(v.tr("(waiting for output)", "（等待输出）"), v.theme.Muted)
	default:
		v.line(v.tr("(no output)", "（无输出）"), v.theme.Muted)
	}
}
