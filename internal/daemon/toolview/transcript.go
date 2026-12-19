package toolview

import (
	"bytes"
	"encoding/json"
	"regexp"

	"github.com/yaocccc/mogu/internal/view"
)

// Child is a row address and the native descriptor, not an authorization to
// open it. The driver checks descriptor validity and session binding.
type Child struct {
	Index  int
	Active bool
	Model  string
	Ref    json.RawMessage
}

// HasChildren checks for a declared child reader without inspecting a tool payload.
func (r *Registry) HasChildren(driver, name string) bool {
	return r.lookup("transcript", driver, name) != nil
}

// childRows admits only explicit nonnegative task numbers. Check duplicates
// even beyond the row cap, without copying any of their descriptors.
func (e *evaluation) childRows(sub *node, visit func(int, *node)) {
	items := e.lookup(sub.get("each"), nil).items()
	positions := make(map[int]int)
	for i, row := range items {
		n, ok := e.lookup(sub.get("index"), row).integer()
		if !e.ok() {
			return
		}
		if !ok || n < 0 || int64(int(n)) != n {
			continue
		}
		index := int(n)
		if _, seen := positions[index]; seen {
			positions[index] = -1
		} else if i < maxRows {
			positions[index] = i
		}
	}
	for i, row := range items[:min(len(items), maxRows)] {
		n, ok := e.lookup(sub.get("index"), row).integer()
		if pos, seen := positions[int(n)]; ok && seen && pos == i && e.ok() {
			visit(int(n), row)
		}
	}
}

func (r *Registry) Children(driver, name string, details json.RawMessage) (rpc string, children []Child) {
	t := r.lookup("transcript", driver, name)
	if t == nil {
		return "", nil
	}
	e := t.start(nil, details)
	if e == nil {
		return "", nil
	}
	sub := t.root
	e.childRows(sub, func(index int, row *node) {
		c := Child{Index: index}
		if ref := e.lookup(sub.get("ref"), row); ref != nil && e.spend(len(ref.raw)) {
			c.Ref = bytes.Clone(ref.raw)
		}
		if cond := sub.get("active"); cond != nil {
			c.Active = e.matches(cond, row)
		}
		model := e.lookup(sub.get("model"), row).str()
		if e.spend(len(model)) {
			c.Model = clean(model)
		}
		children = append(children, c)
	})
	if !e.ok() {
		return "", nil
	}
	return t.SubsessionRPC(), children
}

// Redact only the display evaluation's parsed nodes, never the native input.
// Ancestor JSON/lines projections must not indirectly serialize a private ref.
func (e *displayEval) hideRefs(sub *node) {
	each := sub.get("each")
	list := e.lookup(each, nil)
	if list == nil {
		return
	}
	found := false
	path := sub.get("ref")
	for _, row := range list.items() {
		if !e.ok() {
			return
		}
		ref := e.lookup(path, row)
		if ref == nil {
			continue
		}
		found = true
		ref.hidden = true
		hideAncestors(row, path)
	}
	if found {
		hideAncestors(e.details, each)
		list.raw = nil
	}
}

func hideAncestors(n, path *node) {
	for _, k := range path.path[1:] {
		n.raw = nil
		n = n.get(k)
	}
}

// Only advertise v1 recording descriptors. This presentation check is not a
// grant: the host validates the descriptor again for every actual read.
var recordingID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (e *displayEval) recording(sub, v, row *node) *view.DisplayOpen {
	if v.get("each").str() != sub.get("each").str() || v.get("key").str() != sub.get("index").str() {
		return nil
	}
	h := e.inspector()
	if !h.matches(sub.get("when"), nil) {
		return nil
	}
	var o *view.DisplayOpen
	h.childRows(sub, func(index int, item *node) {
		if item != row {
			return
		}
		ref := row
		for _, k := range sub.get("ref").path[1:] {
			ref = ref.get(k)
		}
		if ref == nil || !h.spend(len(ref.raw)) {
			return
		}
		var descriptor struct {
			Version    int
			ID         string
			Incomplete bool
			Error      string
		}
		if json.Unmarshal(ref.raw, &descriptor) != nil || descriptor.Version != 1 || !recordingID.MatchString(descriptor.ID) {
			return
		}
		o = &view.DisplayOpen{Kind: "subsession", Task: index, CollapseTools: sub.flag("collapseTools")}
		s := scope{row: row}
		o.Header = h.blocks(sub.get("header"), s)
		o.Intro = h.blocks(sub.get("intro"), s)
	})
	if !h.ok() {
		return nil
	}
	return o
}
