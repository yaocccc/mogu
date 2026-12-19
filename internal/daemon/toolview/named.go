package toolview

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/view"
)

// Scope is supplied by the host. Writer epochs are checked per read, not
// signed into historical cards that survive writer activation.
type Scope struct {
	Session       string
	SkipRecording bool // Named only; never changes action identity or ref redaction.
}

var (
	// ErrTarget intentionally does not distinguish stale, hidden and forged targets.
	ErrTarget = errors.New("tool view target unavailable")
	// ErrBudget reports a work limit reached while evaluating the selected view.
	ErrBudget = errors.New("tool view evaluation budget exceeded")
)

// actions exists only during one card evaluation. The single match (if any)
// points into that evaluation's native tree, not an index or a cached snapshot.
type actions struct {
	secret        []byte
	views         *node
	target        string
	selected, row *node
}

func (r *Registry) actions(driver string, item view.Item, s Scope, t *Template, target string) *actions {
	// encoding/json replaces invalid UTF-8. Never conflate two distinct
	// native identities while framing the HMAC input.
	if !utf8.ValidString(item.ID) || !utf8.ValidString(item.ToolName) || !utf8.ValidString(s.Session) {
		return nil
	}
	mac := hmac.New(sha256.New, r.secret[:])
	json.NewEncoder(mac).Encode([]any{s.Session, driver, item.ToolName, item.ID, t.plugin})
	return &actions{secret: mac.Sum(nil), views: t.root.get("views"), target: target}
}

// String and numeric keys share the visible namespace (and duplicate
// checks), but a type change must not turn a previous ID into a new grant.
func (e *evaluation) rowKey(path, row *node) (string, any) {
	n := e.lookup(path, row)
	if i, ok := n.integer(); ok && i >= 0 {
		return strconv.FormatInt(i, 10), i
	}
	k := n.str()
	if len(k) > 128 || strings.TrimSpace(k) == "" || strings.IndexFunc(k, unicode.IsControl) >= 0 || clean(k) != k {
		return "", nil
	}
	return k, k
}

func (a *actions) issue(on *node, key any, row *node) *view.DisplayAction {
	if a == nil || on == nil {
		return nil
	}
	click := on.get("click")
	name := click.get("view").str()
	mac := hmac.New(sha256.New, a.secret)
	json.NewEncoder(mac).Encode([2]any{name, key})
	id := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if hmac.Equal([]byte(id), []byte(a.target)) {
		a.selected = a.views.get(name)
		a.row = row
	}
	return &view.DisplayAction{ID: id, Label: click.get("label").str()}
}

// Named replays the current bounded card before evaluating one selected view.
// It never reads a recording, invokes plugin code, or authorizes a later RPC.
func (r *Registry) Named(driver string, item view.Item, binding Scope, target string) (*view.PluginView, *view.DisplayOpen, error) {
	if len(target) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return nil, nil, ErrTarget
	}
	_, card := r.card(driver, item, binding, target)
	if card == nil || card.actions == nil || card.actions.selected == nil {
		return nil, nil, ErrTarget
	}
	v, row := card.actions.selected, card.actions.row
	e := card.inspector()
	s := scope{row: row}
	open := &view.PluginView{Container: "inspector"}
	open.Title = plain(e.emit(e.spans(v.get("title"), s)))
	if strings.TrimSpace(open.Title) == "" {
		open.Title = clean(item.ToolName)
	}
	open.Blocks = e.blocks(v.get("blocks"), s)
	if !e.ok() {
		return nil, nil, ErrBudget
	}
	if len(open.Blocks) == 0 {
		open.Blocks = []view.DisplayBlock{}
	}
	var recording *view.DisplayOpen
	if !binding.SkipRecording && row != nil {
		if tr := r.lookup("transcript", driver, item.ToolName); tr != nil {
			recording = card.recording(tr.root, v, row)
		}
	}
	fitInspector(open, recording)
	return open, recording, nil
}

func (e *displayEval) inspector() *displayEval {
	child := &displayEval{evaluation: newEvaluation(), named: true, output: e.output}
	child.arguments, child.details = e.arguments, e.details
	child.remaining = detailLimit
	return child
}

// Charge the actual result, including framing, escaping, title and optional
// transcript metadata. Short fields and list keys survive large reports.
func fitInspector(open *view.PluginView, recording *view.DisplayOpen) {
	result := struct {
		Open       *view.PluginView  `json:"open"`
		Transcript *view.DisplayOpen `json:"transcript,omitempty"`
	}{open, recording}
	for limit := 8192; limit >= 64; limit /= 2 {
		if fits(result, detailLimit) {
			return
		}
		open.Title = excerpt(open.Title, limit)
		clipBlocks(open.Blocks, limit)
		if recording != nil {
			clipBlocks(recording.Header, limit)
			clipBlocks(recording.Intro, limit)
		}
	}
	if fits(result, detailLimit) {
		return
	}
	// Nested lists can exceed the envelope on framing alone. Preserve a
	// readable prefix with omission counts before falling back to a marker.
	if recording != nil {
		recording.Header = nil
		recording.Intro = nil
	}
	for limit := maxRows / 2; limit > 0; limit /= 2 {
		if fits(result, detailLimit) {
			return
		}
		limitRows(open.Blocks, limit)
	}
	if !fits(result, detailLimit) {
		open.Blocks = []view.DisplayBlock{{Kind: "text", Spans: []view.PluginSpan{{Text: "…"}}}}
	}
}

func limitRows(blocks []view.DisplayBlock, limit int) {
	for i := range blocks {
		b := &blocks[i]
		if len(b.Rows) > limit {
			b.Omitted += len(b.Rows) - limit
			clear(b.Rows[limit:])
			b.Rows = b.Rows[:limit]
		}
		limitRows(b.Blocks, limit)
		for _, row := range b.Rows {
			limitRows(row.Blocks, limit)
		}
	}
}

func clipSpans(spans []view.PluginSpan, limit int) {
	for i := range spans {
		spans[i].Text = excerpt(spans[i].Text, limit)
	}
}

func clipBlocks(blocks []view.DisplayBlock, limit int) {
	for i := range blocks {
		b := &blocks[i]
		b.Text = excerpt(b.Text, limit)
		b.Label = excerpt(b.Label, limit)
		clipSpans(b.Spans, limit)
		clipBlocks(b.Blocks, limit)
		for j := range b.Rows {
			row := &b.Rows[j]
			row.MarkerLabel = excerpt(row.MarkerLabel, limit)
			clipSpans(row.Spans, limit)
			clipSpans(row.Meta, limit)
			clipSpans(row.Marker, limit)
			clipSpans(row.Hint, limit)
			clipBlocks(row.Blocks, limit)
		}
	}
}
