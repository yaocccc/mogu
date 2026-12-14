package plugin

import (
	"errors"
	"math"
	"slices"
	"strings"

	lua "github.com/yuin/gopher-lua"
)

type Footer struct {
	Title, TitleZh string
	Meters         []Meter
	Details        []FooterDetail
}

type FooterDetail struct {
	Label, Value string
	Tone         string
	ResetAt      int64
}

func (f Footer) visible() bool {
	return len(f.Meters) != 0 || len(f.Details) != 0
}

type MeterCard struct {
	ID, Title, TitleZh string
	Meters             []Meter
}

func (c MeterCard) equal(other MeterCard) bool {
	return c.ID == other.ID && c.Title == other.Title && c.TitleZh == other.TitleZh && slices.Equal(c.Meters, other.Meters)
}

type Meter struct {
	Label, Short string
	Percent      float64
	Tone         string
	ResetAt      int64
}

func (f Footer) equal(other Footer) bool {
	return f.Title == other.Title && f.TitleZh == other.TitleZh && slices.Equal(f.Meters, other.Meters) && slices.Equal(f.Details, other.Details)
}

type meterRenderer struct {
	title, titleZh string
	fn, details    *lua.LFunction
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

func (v *vm) registerMeters(area int) lua.LGFunction {
	return func(L *lua.LState) int {
		spec := L.CheckTable(1)
		title, ok := meterText(spec, "title", 64, true)
		titleZh, zhOK := meterText(spec, "titleZh", 64, false)
		fn, _ := spec.RawGetString("render").(*lua.LFunction)
		if !v.registering || v.meters[area] != nil || L.GetTop() != 1 || !ok || !zhOK || fn == nil {
			L.RaiseError("invalid meter registration")
		}
		r := &meterRenderer{title: title, titleZh: titleZh, fn: fn}
		if raw := spec.RawGetString("details"); area == sidebar && raw != lua.LNil {
			r.details, _ = raw.(*lua.LFunction)
			if r.details == nil {
				L.RaiseError("invalid footer details")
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
	value, valueOK := meterText(item, "value", 64, true)
	tone, reset, ok := rowStyle(item)
	return FooterDetail{label, value, tone, reset}, labelOK && valueOK && ok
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
