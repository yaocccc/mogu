package tooldetail

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/tui/render/tooldata"

	"github.com/yaocccc/mogu/internal/view"
)

// generic follows the transcript card's parameter/result hierarchy, but never
// folds fields, clips output, or guesses a schema for an unfamiliar tool.
func (v *renderer) generic(item view.Item, details map[string]any, empty bool) {
	v.genericParameters(item.Arguments)
	if item.Running {
		v.line(v.tr("● Running", "● 运行中"), v.theme.Warning)
	}
	// Empty and whitespace-only output is text, not JSON null. Preserve its
	// original blank lines instead of manufacturing a structured value.
	if strings.TrimSpace(item.Text) != "" {
		if value, ok := tooldata.DecodeText(item.Text); ok {
			v.genericShape(value)
			v.heading(v.tr("Result", "结果"))
			v.fields(value, "", true, "")
			// Suppress only a complete object duplicate. Other details (including
			// arrays and scalar values) remain owned by the shared fallback.
			var resultJSON, detailsJSON bytes.Buffer
			if object, ok := value.(map[string]any); ok && len(object) > 0 && len(details) > 0 &&
				json.Compact(&resultJSON, []byte(item.Text)) == nil && json.Compact(&detailsJSON, item.Details) == nil &&
				bytes.Equal(resultJSON.Bytes(), detailsJSON.Bytes()) {
				clear(details)
			}
			return
		}
	}
	if item.Text != "" {
		v.output(item.Text)
	} else if item.Running {
		v.line(v.tr("Waiting for output…", "等待输出…"), v.theme.Muted)
	} else if len(details) == 0 && empty && len(item.Images) == 0 {
		if item.HasResult {
			v.line(v.tr("(empty result)", "（结果为空）"), v.theme.Muted)
		} else {
			v.line(v.tr("No result recorded", "没有记录结果"), v.theme.Muted)
		}
	}
}

// Parameters use the same subdued hierarchy as the compact card. Unlike its
// single-line preview, every supplied value remains available in the inspector.
func (v *renderer) genericParameters(raw json.RawMessage) {
	value, valid := decodeJSON(raw)
	if !valid {
		v.line(v.tr("Parameters unavailable · incomplete or invalid payload", "参数不可用 · 数据不完整或无效"), v.theme.Warning)
		v.line(string(raw), v.theme.Muted)
		return
	}
	if value == nil {
		return
	}
	if object, ok := value.(map[string]any); ok && len(object) == 0 {
		return
	}
	v.line(v.tr("Parameters", "参数"), v.theme.Muted)
	v.fields(value, "", true, v.theme.Muted)
}

func (v *renderer) genericShape(value any) {
	switch x := value.(type) {
	case map[string]any:
		v.line(fmt.Sprintf(v.tr("Object · %d fields", "对象 · %d 个字段"), len(x)), v.theme.Muted)
	case []any:
		v.line(fmt.Sprintf(v.tr("List · %d items", "列表 · %d 项"), len(x)), v.theme.Muted)
	}
}

func (v *renderer) genericScalar(value any) (string, string) {
	switch x := value.(type) {
	case nil:
		return "null", v.theme.Muted
	case bool:
		return fmt.Sprint(x), v.theme.Muted
	case json.Number:
		return string(x), v.theme.Accent
	default:
		return v.scalar(value), v.theme.Text
	}
}
