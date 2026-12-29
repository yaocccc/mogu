package native

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Thread is an in-memory projection of one complete correlated read. An
// observed leaf is not an idle certificate or an acknowledgement of a write.
type Thread struct {
	root      string
	rows      []entry
	positions map[string]int
	turns     map[string]turnEvidence
	order     []string
}
type turnEvidence struct {
	status     driver.TurnOutcome
	errored    bool
	start, end int // half-open row range, including synthetic outcome
}
type entry struct {
	record      driver.Record
	item        session.Item
	fingerprint string
	compacted   bool
	itemID      string // native user identity, independent of thread-scoped cursors
}

// Turn is one native turn from a verified response.
type Turn struct {
	ID, Status string
	ItemsView  json.RawMessage
	Items      []json.RawMessage
	Error      *struct{ Message string }
}
type readResult struct {
	Thread struct {
		ID, CWD, SessionID, ForkedFromID, ParentThreadID, HistoryMode string
		Turns                                                         []Turn
	}
}

// DecodeRead requires the result (NOT envelope) of thread/read(includeTurns:
// true). A metadata-only read with turns:[] cannot be distinguished here.
func DecodeRead(ctx context.Context, s Scope, k driver.NativeKey, cwd string, result json.RawMessage) (*Thread, error) {
	return decode(ctx, s, k, cwd, result, false, nil)
}

// DecodeHydrated is for a caller that has authenticated ALL turns and items
// of a paginated thread at one version. Already checked turns can be
// supplied separately to avoid serializing and decoding the whole history.
func DecodeHydrated(ctx context.Context, s Scope, k driver.NativeKey, cwd string, result json.RawMessage, turns ...Turn) (*Thread, error) {
	return decode(ctx, s, k, cwd, result, true, turns)
}
func decode(ctx context.Context, s Scope, k driver.NativeKey, cwd string, result json.RawMessage, hydrated bool, turns []Turn) (*Thread, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.Check(k); err != nil {
		return nil, err
	}
	var r readResult
	if len(result) > 64<<20 {
		return nil, driver.ErrHistory
	}
	if err := DecodeUnique(ctx, result, &r); err != nil {
		return nil, err
	}
	t := r.Thread
	if turns != nil {
		if t.HistoryMode != "paginated" {
			return nil, driver.ErrHistory
		}
		t.Turns = turns
	}
	if t.ID != k.ID || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd || t.CWD != cwd || !ValidToken(t.SessionID) || t.Turns == nil || t.HistoryMode != "" && t.HistoryMode != "legacy" && !(hydrated && t.HistoryMode == "paginated") {
		return nil, driver.ErrHistory
	}
	branch := digest("branch.v1", k.Namespace, k.ID, t.SessionID, t.ForkedFromID, t.ParentThreadID, cwd)
	h := &Thread{root: digest("root.v1", branch), positions: map[string]int{"": 0}}
	h.turns = make(map[string]turnEvidence, len(t.Turns))
	for _, turn := range t.Turns {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var coverage string
		if turn.ItemsView != nil && (json.Unmarshal(turn.ItemsView, &coverage) != nil || coverage != "full") {
			return nil, driver.ErrHistory
		}
		if !ValidToken(turn.ID) || h.turns[turn.ID].status != "" || turn.Items == nil {
			return nil, driver.ErrHistory
		}
		evidence := turnEvidence{status: driver.TurnOutcome(turn.Status), start: len(h.rows)}
		switch turn.Status {
		case "completed", "failed", "interrupted", "inProgress":
		default:
			return nil, driver.ErrHistory
		}
		for n, raw := range turn.Items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var i wireItem
			if err := json.Unmarshal(raw, &i); err != nil {
				var typeErr *json.UnmarshalTypeError
				if !errors.As(err, &typeErr) {
					return nil, driver.ErrHistory
				}
				var tag struct{ Type, ID string }
				if json.Unmarshal(raw, &tag) != nil || !ValidToken(tag.Type) || isKnownWireItemType(tag.Type) {
					return nil, driver.ErrHistory
				}
				i = wireItem{Type: tag.Type, ID: tag.ID}
			} else if !ValidToken(i.Type) {
				return nil, driver.ErrHistory
			}
			id, err := Cursor(k, turn.ID, i.ID)
			if err != nil {
				return nil, driver.ErrHistory
			}
			item, role, txt, err := i.project(id)
			if err != nil {
				return nil, err
			}
			if role == "other" {
				// Position within the native turn stays stable across history pages.
				item.Text += fmt.Sprintf(" · %d/%d", n+1, len(turn.Items))
			}
			if err = h.add(raw, id, item, role, txt, i.Type == "contextCompaction"); err != nil {
				return nil, err
			}
			if role == "user" {
				h.rows[len(h.rows)-1].itemID = i.ID
			}
		}
		if turn.Status == "failed" || turn.Status == "interrupted" || turn.Error != nil {
			msg := turn.Status
			detail := msg
			if turn.Error != nil {
				// Hash the original for history integrity; only expose the class.
				detail = turn.Error.Message
				msg = "Codex turn error"
			}
			id := digest("turn-outcome.v1", k.Namespace, k.ID, turn.ID)
			raw, _ := json.Marshal([]string{turn.Status, detail})
			if err := h.add(raw, id, session.Item{ID: id, Role: "custom", Text: msg, Error: turn.Status == "failed" || turn.Error != nil}, "outcome", "", false); err != nil {
				return nil, err
			}
		}
		evidence.end, evidence.errored = len(h.rows), turn.Error != nil
		h.turns[turn.ID] = evidence
		h.order = append(h.order, turn.ID)
	}
	return h, nil
}

func isKnownWireItemType(typ string) bool {
	switch typ {
	case "userMessage", "agentMessage", "plan", "reasoning", "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall", "functionCallOutput", "webSearch", "collabAgentToolCall":
		return true
	}
	return false
}

// Outcome distinguishes an absent turn from a present but contradictory
// terminal. Neither is proof of success, but only the latter vetoes a live end.
func (h *Thread) Outcome(turn string) (driver.TurnOutcome, bool) {
	t, ok := h.turns[turn]
	if t.status == driver.TurnCompleted && t.errored {
		return driver.NoTurnEvidence, true
	}
	return t.status, ok
}

// UserCursors identifies the user messages of this turn in native item order.
func (h *Thread) UserCursors(turn string) []string {
	t := h.turns[turn]
	var cursors []string
	for _, row := range h.rows[t.start:t.end] {
		if row.record.Role == "user" {
			cursors = append(cursors, row.record.ID)
		}
	}
	return cursors
}

func (h *Thread) LastTurn() string {
	if len(h.order) == 0 {
		return ""
	}
	return h.order[len(h.order)-1]
}
func (h *Thread) RootFingerprint() string { return h.root }
func (h *Thread) add(raw json.RawMessage, id string, v session.Item, role, text string, compact bool) error {
	if _, ok := h.positions[id]; ok {
		return driver.ErrHistory
	}
	parent, prev := "", h.root
	if len(h.rows) > 0 {
		p := h.rows[len(h.rows)-1]
		parent, prev, compact = p.record.ID, p.fingerprint, compact || p.compacted
	}
	// Ignore JSON member order/whitespace, not unknown fields. In particular a
	// rewritten tool result invalidates the prefix even when not exported.
	sum, e := fsutil.CanonicalJSONDigest(raw, false)
	if e != nil {
		return driver.ErrHistory
	}
	fp := digest("chain.v1", prev, id, hex.EncodeToString(sum[:]))
	h.rows = append(h.rows, entry{driver.Record{ID: id, Parent: parent, Role: role, Text: text}, v, fp, compact, ""})
	h.positions[id] = len(h.rows)
	return nil
}

// A metadata-only reader needs neither cloned display blocks nor user text.
func (h *Thread) Tip() driver.Span {
	if len(h.rows) == 0 {
		return driver.Span{Fingerprint: h.root}
	}
	v := h.rows[len(h.rows)-1]
	return driver.Span{Through: v.record.ID, Fingerprint: v.fingerprint}
}
func (h *Thread) Project(span driver.Span) (session.ProjectedSpan, error) {
	bad := func() (session.ProjectedSpan, error) { return session.ProjectedSpan{}, driver.ErrHistory }
	a, ok := h.positions[span.After]
	if !ok {
		return bad()
	}
	b := len(h.rows)
	if span.Through != "" {
		b, ok = h.positions[span.Through]
		if !ok {
			return bad()
		}
	} else if span.Fingerprint != "" {
		return bad()
	}
	if a > b {
		return bad()
	}
	p := session.ProjectedSpan{History: driver.History{Fingerprint: h.root}, MessageCount: b - a}
	if a > 0 {
		p.AfterFingerprint = h.rows[a-1].fingerprint
	}
	if b > 0 {
		last := h.rows[b-1]
		p.History.Through, p.History.Fingerprint, p.History.Compacted = last.record.ID, last.fingerprint, last.compacted
	}
	if span.Fingerprint != "" && span.Fingerprint != p.History.Fingerprint {
		return bad()
	}
	for j, e := range h.rows[a:b] {
		p.History.Records = append(p.History.Records, e.record)
		v := e.item
		v.Arguments = slices.Clone(v.Arguments)
		v.Details = slices.Clone(v.Details)
		v.Images = slices.Clone(v.Images)
		v.MessageIndex = j + 1
		p.Items = append(p.Items, v)
		p.ItemEntries = append(p.ItemEntries, e.record.ID)
	}
	return p, nil
}
