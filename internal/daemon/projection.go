package daemon

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/extensions/protocol"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func (h *handle) apply(batch []rpc.Event) {
	var records []json.RawMessage
	var failure error
	changed, settled := false, false
	now := time.Now()
	for _, ev := range batch {
		if ev.Err != nil {
			failure = ev.Err
			continue
		}
		raw := ev.Data
		var e struct{ Type string }
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if e.Type != "extension_ui_request" {
			h.rev++ // overtakes snapshot queries started before this event
		}
		h.contextStatsEvent(e.Type)
		switch e.Type {
		case "extension_ui_request":
			h.uiRequest(raw, now)
		case "agent_start":
			h.pendingRun = false
			h.modified = now.UnixMilli()
		case "agent_settled":
			h.pendingRun = false
			h.settled++
			changed = true
			settled = true
		case "session_info_changed":
			changed = true
		}
		if e.Type == "message_end" {
			var m struct {
				Message struct{ Role, StopReason, ErrorMessage string }
			}
			if json.Unmarshal(raw, &m) == nil && m.Message.Role == "assistant" && m.Message.StopReason == "error" && m.Message.ErrorMessage != "" {
				h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: "error", Message: m.Message.ErrorMessage})
			}
		}
		records = append(records, raw)
		h.working.Apply(raw, now)
	}
	refresh := h.state.ApplyBatch(records)
	if len(records) > 0 {
		h.touch()
		if changed {
			h.modified = now.UnixMilli()
		}
		h.publish()
	}
	if failure != nil {
		h.failed(failure)
		return
	}
	if refresh {
		h.requestRefresh(nil)
	}
	if settled {
		h.requestGit() // a run may have changed the work tree
	}
	if changed {
		h.s.changed()
	}
}
func (h *handle) uiRequest(raw json.RawMessage, now time.Time) {
	var e struct {
		ID, Method, Title, Message, Placeholder, Prefill, Text, StatusKey, StatusText, WidgetKey, WidgetPlacement, NotifyType string
		Options, WidgetLines                                                                                                  []string
		Timeout                                                                                                               int
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	switch e.Method {
	case "select", "confirm", "input", "editor":
		if e.ID == "" || slices.ContainsFunc(h.dialogs, func(d proto.Dialog) bool { return d.ID == e.ID }) {
			return
		}
		h.dialogs = append(h.dialogs, proto.Dialog{
			ID: e.ID, Method: e.Method, Title: e.Title, Message: e.Message,
			Placeholder: e.Placeholder, Prefill: e.Prefill, Options: e.Options,
			Created: now.UnixMilli(), TimeoutMS: e.Timeout, Raw: raw,
		})
	case "setStatus":
		if h.statuses == nil {
			h.statuses = map[string]string{}
		}
		if e.StatusText == "" {
			delete(h.statuses, e.StatusKey)
		} else {
			h.statuses[e.StatusKey] = e.StatusText
		}
	case "setWidget":
		i := slices.IndexFunc(h.widgets, func(w proto.Widget) bool { return w.Key == e.WidgetKey })
		if e.WidgetLines == nil {
			if i >= 0 {
				h.widgets = slices.Delete(h.widgets, i, i+1)
			}
			return
		}
		w := proto.Widget{Key: e.WidgetKey, Lines: e.WidgetLines, Placement: e.WidgetPlacement}
		if i < 0 {
			h.widgets = append(h.widgets, w)
		} else {
			h.widgets[i] = w
		}
	case "notify":
		msg := e.Message
		if strings.HasPrefix(msg, "pi-ui:rpc:v1:") {
			return
		}
		var code string
		var params *view.NoticeParams
		if ev, ok := protocol.DecodeEvent(msg); ok {
			if ev.Name == "codex.settings-saved" {
				h.fastSaved(ev.Data)
			}
			msg = protocol.Notice(ev)
			if msg == "" {
				return
			}
			if c, p, ok := protocol.Structured(ev); ok {
				code, params = c, &p
			}
		}
		level := e.NotifyType
		if level != "warning" && level != "error" {
			level = "info"
		}
		h.emit(proto.EventSessionNotify, proto.Notify{Session: h.id, Level: level, Message: msg, Code: code, Params: params})
	case "set_editor_text":
		h.emit(proto.EventSessionEditor, proto.EditorText{Session: h.id, Text: e.Text})
	}
}
func titleOf(s *session.State) string {
	if strings.TrimSpace(s.Name) != "" {
		return s.Name
	}
	var chars [100]rune
	n := 0
	space := false
	for _, r := range session.DisplayName(*s) {
		if unicode.IsSpace(r) {
			space = n > 0
			continue
		}
		if space && n < len(chars) {
			chars[n] = ' '
			n++
			space = false
		}
		if n == len(chars) {
			chars[n-1] = '…'
			break
		}
		chars[n] = r
		n++
	}
	if n == 0 {
		return "New session"
	}
	return string(chars[:n])
}
func (h *handle) meta() proto.SessionMeta {
	s := &h.state
	status := proto.StatusIdle
	switch {
	case len(h.dialogs) > 0:
		status = proto.StatusWaiting
	case s.Busy || h.pendingRun || s.Compacting:
		status = proto.StatusWorking
	case h.phase == proto.PhaseFailed:
		status = proto.StatusError
	}
	m := proto.SessionMeta{
		SessionInfo: proto.SessionInfo{
			Session: h.id, NativeID: s.ID, File: h.file, Cwd: s.Cwd,
			Name: s.Name, Title: titleOf(s), Phase: h.phase, Status: status,
			Modified: h.modified, ReadOnly: h.owner != "", Owner: h.owner, Error: h.failure,
		},
		Busy: s.Busy || h.pendingRun, Compacting: s.Compacting,
		Model: view.ModelInfo(s.Model), Stats: view.Stats(s.Stats), Thinking: s.Thinking, Fast: h.fastEffective(),
		Steering: slices.Clone(s.Steering), FollowUp: slices.Clone(s.FollowUp),
		Working: view.Working(h.working.View()), MessageCount: s.MessageCount,
		Dialogs: slices.Clone(h.dialogs), Statuses: maps.Clone(h.statuses), Widgets: slices.Clone(h.widgets),
		Git: h.git, // replaced on change, never mutated
	}
	for _, p := range s.Plan {
		m.Plan = append(m.Plan, view.PlanStep(p))
	}
	return m
}
func item(a session.Item) view.Item {
	v := view.Item{
		ID: a.ID, Role: a.Role, Text: a.Text, Thinking: a.Thinking,
		ToolID: a.ToolID, ToolName: a.ToolName, Arguments: a.Arguments, Details: a.Details,
		EstimatedTokens: a.EstimatedTokens, MessageIndex: a.MessageIndex,
		Running: a.Running, Error: a.Error, HasResult: a.HasResult,
	}
	if a.Compaction != nil {
		c := view.CompactionMetrics(*a.Compaction)
		v.Compaction = &c
	}
	for _, i := range a.Images {
		v.Images = append(v.Images, view.Image(i))
	}
	return v
}
func sameNonText(a, b view.Item) bool {
	return a.ID == b.ID && a.Role == b.Role && a.ToolID == b.ToolID && a.ToolName == b.ToolName &&
		a.MessageIndex == b.MessageIndex && a.EstimatedTokens == b.EstimatedTokens &&
		a.Running == b.Running && a.HasResult == b.HasResult && a.Error == b.Error &&
		bytes.Equal(a.Arguments, b.Arguments) && bytes.Equal(a.Details, b.Details) && slices.Equal(a.Images, b.Images) &&
		(a.Compaction == b.Compaction || a.Compaction != nil && b.Compaction != nil && *a.Compaction == *b.Compaction)
}
func (h *handle) publish() {
	old := h.snapshot
	m := h.meta()
	p := proto.Patch{Session: h.id, Revision: old.Revision + 1}
	if !reflect.DeepEqual(old.Meta, m) {
		p.Meta = &m
	}
	// State.project installs a new slice; it never edits an earlier projection.
	// A metadata-only update can therefore reuse the existing wire transcript.
	next := old.Items
	n := len(h.state.Items)
	if len(h.projected) != n || (n != 0 && &h.projected[0] != &h.state.Items[0]) {
		h.projected = h.state.Items
		// Snapshots and patches are encoded before leaving this actor. Reuse
		// this backing array, comparing each old block before replacing it.
		if n > len(next) {
			next = slices.Grow(next, n-len(next))
		} else {
			clear(next[n:])
		}
		next = next[:n]
		for i, a := range h.state.Items {
			v := item(a)
			b := next[i]
			next[i] = v
			if p.Items != nil {
				continue
			}
			if i < len(old.Items) {
				if sameNonText(b, v) {
					if b.Text == v.Text && b.Thinking == v.Thinking {
						continue
					}
					if strings.HasPrefix(v.Text, b.Text) && strings.HasPrefix(v.Thinking, b.Thinking) {
						p.Deltas = append(p.Deltas, proto.ItemDelta{Index: i, ID: v.ID, Text: v.Text[len(b.Text):], Thinking: v.Thinking[len(b.Thinking):]})
						continue
					}
				}
			}
			p.Items = &proto.ItemsPatch{Start: i, Items: next[i:]}
		}
		if p.Items == nil && n < len(old.Items) {
			p.Items = &proto.ItemsPatch{Start: n, Items: []view.Item{}}
		}
	}
	if p.Items == nil && len(p.Deltas) == 0 && p.Meta == nil {
		return
	}
	h.advanceItemSizes(p, len(old.Items), next)
	h.snapshot = proto.Snapshot{Revision: p.Revision, Meta: m, Items: next}
	if old.Meta.SessionInfo != m.SessionInfo {
		h.s.update(h, m.SessionInfo)
	}
	h.emitPatch(p)
}
