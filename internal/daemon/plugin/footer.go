package plugin

import (
	"errors"
	"math"
	"slices"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

type Footer struct {
	Title, TitleZh   string
	Variant, Popover string
	Meters           []Meter
	Details          []FooterDetail
}

type FooterDetail struct {
	Label, Value string
	Spans        []Span
	Tone         string
	ResetAt      int64
}

func (f Footer) visible() bool {
	return len(f.Meters) != 0 || (len(f.Details) != 0 && f.Popover != "none")
}

type MeterCard struct {
	ID, Title, TitleZh string
	Variant, Popover   string
	Meters             []Meter
	Details            []FooterDetail
}

func (c MeterCard) equal(other MeterCard) bool {
	return c.ID == other.ID && c.Title == other.Title && c.TitleZh == other.TitleZh &&
		c.Variant == other.Variant && c.Popover == other.Popover && slices.Equal(c.Meters, other.Meters) &&
		slices.EqualFunc(c.Details, other.Details, FooterDetail.equal)
}

type Meter struct {
	Label, Short string
	Percent      float64
	Tone         string
	ResetAt      int64
}

func (f Footer) equal(other Footer) bool {
	return f.Title == other.Title && f.TitleZh == other.TitleZh &&
		f.Variant == other.Variant && f.Popover == other.Popover && slices.Equal(f.Meters, other.Meters) &&
		slices.EqualFunc(f.Details, other.Details, FooterDetail.equal)
}

func (d FooterDetail) equal(other FooterDetail) bool {
	return d.Label == other.Label && d.Value == other.Value && d.Tone == other.Tone &&
		d.ResetAt == other.ResetAt && slices.Equal(d.Spans, other.Spans)
}

type meterRenderer struct {
	title, titleZh   string
	variant, popover string
	fn, details      *lua.LFunction
}

func meterText(t *lua.LTable, key string, limit int, required bool) (string, bool) {
	value := t.RawGetString(key)
	if value == lua.LNil && !required {
		return "", true
	}
	v, ok := value.(lua.LString)
	s := string(v)
	return s, ok && (!required || s != "") && validText(s, limit) && !strings.ContainsAny(s, "\n\t")
}

func meterOption(spec *lua.LTable, key string, allowed ...string) (string, bool) {
	raw := spec.RawGetString(key)
	if raw == lua.LNil {
		return "", true
	}
	value, ok := raw.(lua.LString)
	return string(value), ok && slices.Contains(allowed, string(value))
}

func (v *vm) registerMeters(area int) lua.LGFunction {
	variants := []string{"bars", "compact"}
	if area == sidebar {
		variants = []string{"compact", "minimal"}
	}
	return func(L *lua.LState) int {
		spec := L.CheckTable(1)
		title, ok := meterText(spec, "title", 64, true)
		titleZh, zhOK := meterText(spec, "titleZh", 64, false)
		variant, variantOK := meterOption(spec, "variant", variants...)
		popover, popoverOK := meterOption(spec, "popover", "hover", "click", "none")
		fn, _ := spec.RawGetString("render").(*lua.LFunction)
		if !v.registering || v.meters[area] != nil || L.GetTop() != 1 || !ok || !zhOK || !variantOK || !popoverOK || fn == nil {
			L.RaiseError("invalid meter registration")
		}
		r := &meterRenderer{title: title, titleZh: titleZh, variant: variant, popover: popover, fn: fn}
		if raw := spec.RawGetString("details"); raw != lua.LNil {
			r.details, _ = raw.(*lua.LFunction)
			if r.details == nil {
				L.RaiseError("invalid meter details")
			}
		}
		v.meters[area] = r
		return 0
	}
}

func renderRows[T any](v *vm, fn *lua.LFunction, limit int, read func(*lua.LTable) (T, bool)) ([]T, error) {
	top := v.L.GetTop()
	if v.call(fn, lua.MultRet) != nil || v.L.GetTop() != top+1 {
		return nil, errors.New("meter render failed")
	}
	list, ok := v.L.Get(-1).(*lua.LTable)
	v.L.Pop(1)
	if !ok {
		return nil, errors.New("invalid meter result")
	}
	var rows []T
	for key, value := list.Next(lua.LNil); key != lua.LNil; key, value = list.Next(key) {
		item, ok := value.(*lua.LTable)
		if !ok || key != lua.LNumber(len(rows)+1) || len(rows) >= limit {
			return nil, errors.New("invalid meter list")
		}
		row, ok := read(item)
		if !ok {
			return nil, errors.New("invalid meter")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func readMeter(item *lua.LTable) (Meter, bool) {
	label, labelOK := meterText(item, "label", 128, true)
	short, shortOK := meterText(item, "short", 16, false)
	tone, reset, ok := rowStyle(item)
	percent, numeric := item.RawGetString("percent").(lua.LNumber)
	if !labelOK || !shortOK || !ok || !numeric || !(percent >= 0 && percent <= 100) {
		return Meter{}, false
	}
	return Meter{label, short, float64(percent), tone, reset}, true
}

func readFooterDetail(item *lua.LTable) (FooterDetail, bool) {
	label, labelOK := meterText(item, "label", 128, true)
	value, spans, valueOK := readInline(item, "value", 64, false)
	tone, reset, ok := rowStyle(item)
	return FooterDetail{Label: label, Value: value, Spans: spans, Tone: tone, ResetAt: reset}, labelOK && valueOK && value != "" && ok
}

func rowStyle(item *lua.LTable) (string, int64, bool) {
	tone, ok := meterText(item, "tone", 7, false)
	if !ok || (tone != "" && tone != "warning" && tone != "danger") {
		return "", 0, false
	}
	var reset int64
	if raw := item.RawGetString("resetAt"); raw != lua.LNil {
		ms, ok := raw.(lua.LNumber)
		if !ok || ms < 0 || ms > 1<<53-1 || math.Trunc(float64(ms)) != float64(ms) {
			return "", 0, false
		}
		reset = int64(ms)
	}
	return tone, reset, true
}
