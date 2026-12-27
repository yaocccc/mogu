package daemon

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

type inboxResult struct {
	op   string
	item proto.InboxItem
}

const inboxSourceLimit = 8192

var inboxMarkdown = strings.NewReplacer("**", "", "`", "", "~~", "")

// Text is for the authenticated UI only. Keep it out of the index, and use
// the same disclosure policy as exported assistant messages. Never expose
// raw dialog fields, draft answers, or backend error envelopes.
func inboxText(text string) string {
	// Never classify a prefix: truncation can remove a closing output fence.
	if text == "" || len(text) > inboxSourceLimit {
		return ""
	}
	raw, ok, _, err := handoff.ExportText("assistant", ansi.Strip(text))
	if !ok || err != nil {
		return ""
	}
	text = strings.Join(strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf)
	}), " ")
	text = strings.TrimLeft(text, "#> ")
	text = inboxMarkdown.Replace(text)
	// Formatting can separate a sensitive field name from its delimiter.
	if text != raw {
		text, ok, _, err = handoff.ExportText("assistant", text)
		if !ok || err != nil {
			return ""
		}
	}
	r := []rune(text)
	if len(r) > 160 {
		return string(r[:159]) + "…"
	}
	return text
}

func inboxQuestion(d proto.Dialog) string {
	if q := d.Questionnaire; q != nil {
		if q.Active >= 0 && q.Active < len(q.Questions) {
			return inboxText(q.Questions[q.Active].Question)
		}
		return inboxText(cmp.Or(q.Problem, d.Title))
	}
	// The message can contain the full proposed command, patches or form
	// context. Only the subscribed preview may render those details.
	return inboxText(d.Title)
}

// A manual reply is hidden from the prompt UI once claimed to prevent
// duplicate answers. Keep the task until the actor confirms resolution.
// Unseen automatic approvals and trust decisions are not user requests.
func (h *handle) inboxDialogs() []proto.Dialog {
	visible := h.interaction.visible
	if len(visible) == len(h.interaction.dialogs) {
		return visible
	}
	rows := slices.Clone(visible)
	for _, r := range h.interaction.dialogs {
		if r.phase == dialogClaimed && r.presented {
			rows = append(rows, r.view)
		}
	}
	return rows
}

// Waiting replaces the visible timestamp, but must not reset the running
// clock (including the daemon fallback when no native start is available).
type inboxActivity struct {
	proto.InboxItem
	workingAt int64
}

// Only immutable session metadata participates. In particular the transcript,
// token counts, tool updates and streaming assistant text are not list inputs.
func liveInbox(i proto.SessionInfo, dialogs []proto.Dialog, prev inboxActivity) inboxActivity {
	if i.Hidden || !running(i.Phase) {
		return inboxActivity{}
	}
	r := proto.InboxItem{
		LogicalID: i.LogicalID, Session: i.Session, Title: cmp.Or(i.Name, i.Title),
		Cwd: i.Cwd, ProjectCwd: i.ProjectCwd, BackendID: cmp.Or(i.Source, i.BackendID), ReadOnly: i.ReadOnly,
	}
	switch {
	case len(dialogs) != 0:
		d := dialogs[0]
		for _, other := range dialogs[1:] {
			if other.Created < d.Created {
				d = other
			}
		}
		r.Kind, r.At, r.Summary = "waiting", d.Created, inboxQuestion(d)
	case i.Status == proto.StatusWorking || i.Phase == proto.PhaseStarting:
		r.Kind, r.At = "working", cmp.Or(prev.workingAt, i.WorkingStartedAt)
	default:
		return inboxActivity{}
	}
	if r.At == 0 {
		r.At = time.Now().UnixMilli()
	}
	start := cmp.Or(prev.workingAt, i.WorkingStartedAt)
	if r.Kind == "working" {
		start = r.At
	}
	return inboxActivity{r, start}
}

func (s *Server) inboxLocked(live []proto.SessionInfo) *proto.InboxSnapshot {
	rows := make([]proto.InboxItem, 0, len(live))
	seen := make(map[string]bool, len(live))
	for _, i := range live {
		h := s.handles[i.Session]
		if i.Hidden {
			seen[i.LogicalID] = true
			continue
		}
		if h == nil || i.LogicalID != "" && seen[i.LogicalID] {
			continue
		}
		r := h.listedTask.InboxItem
		if r.Kind == "" {
			r = s.inbox[i.LogicalID].item
			if r.Kind == "" || r.Read {
				continue
			}
			r.Title, r.Session = cmp.Or(i.Name, i.Title, r.Title), i.Session
		}
		r.ReadOnly = i.ReadOnly
		seen[i.LogicalID] = true
		rows = append(rows, r)
	}
	for id, r := range s.inbox {
		if !seen[id] {
			rows = append(rows, r.item)
		}
	}
	// Deterministic after a handle retires or on reconnect. Clients order
	// across hosts by state and clock-adjusted times.
	slices.SortFunc(rows, func(a, b proto.InboxItem) int {
		return cmp.Compare(cmp.Or(a.LogicalID, a.Session), cmp.Or(b.LogicalID, b.Session))
	})
	return &proto.InboxSnapshot{Items: rows}
}

func (s *Server) loadInbox() error {
	rows, err := s.index.Inbox(s.ctx, "")
	if err != nil {
		return err
	}
	s.inbox = make(map[string]inboxResult)
	for _, v := range rows {
		if !v.Read {
			s.inbox[v.ID] = projectedResult(v)
		}
	}
	return nil
}

func projectedResult(v catalog.InboxResult) inboxResult {
	r := proto.InboxItem{
		LogicalID: v.ID, Title: v.Title, Cwd: v.Cwd, ProjectCwd: v.ProjectCwd, BackendID: v.Instance,
		Kind: v.Kind, At: v.At, Version: v.Version, Read: v.Read,
	}
	if v.Kind == "error" {
		switch v.Cause {
		case catalog.InboxWriterExit:
			r.Summary = "Agent exited during the turn"
		case catalog.InboxTurnFailed:
			r.Summary = "Turn failed"
		default:
			r.Summary = "Turn outcome unknown"
		}
	}
	return inboxResult{op: v.Operation, item: r}
}

// Serialize publication with manual marks, including the catalog read, but
// never hold the server's peer/handle mutex over a disk operation.
func (s *Server) refreshInbox(id, op, summary string) {
	if id == "" || s.index == nil {
		return
	}
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	rows, err := s.index.Inbox(s.ctx, id)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.inbox[id]
	delete(s.readInbox, id)
	if len(rows) == 0 || rows[0].Read {
		delete(s.inbox, id)
	} else {
		r := projectedResult(rows[0])
		// Terminal proof may replace an exit without changing operation or kind.
		if before.op == r.op && before.item.Version == r.item.Version {
			r.item.Summary = before.item.Summary
		}
		if h := s.byLogical[id]; h != nil && h.listed.Title != "" {
			r.item.Title = cmp.Or(r.item.Title, h.listed.Name, h.listed.Title)
		}
		if op == r.op && summary != "" && (r.item.Kind == "unread" || rows[0].Cause == catalog.InboxTurnFailed) {
			r.item.Summary = summary
		}
		maputil.Put(&s.inbox, id, r)
	}
	if s.inbox[id] != before {
		s.broadcastLiveLocked()
	}
}

func (s *Server) markInbox(ctx context.Context, v proto.InboxMarkParams) (proto.InboxItem, error) {
	var r proto.InboxItem
	if v.LogicalID == "" || v.Version == "" {
		return r, problem(proto.CodeBadRequest, "logicalId and version required")
	}
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	s.mu.Lock()
	prior := s.inbox[v.LogicalID]
	if prior.op == "" {
		prior = s.readInbox[v.LogicalID]
	}
	s.mu.Unlock()
	// Read tombstones need not occupy the active set after a restart.
	// An explicit undo still has to present their current CAS token.
	if prior.op == "" {
		rows, err := s.index.Inbox(ctx, v.LogicalID)
		if err != nil {
			return r, problem(proto.CodeInternal, "cannot read inbox")
		}
		if len(rows) != 1 {
			return r, problem(proto.CodeConflict, "inbox result changed")
		}
		prior = projectedResult(rows[0])
	}
	if prior.item.Version != v.Version {
		return r, problem(proto.CodeConflict, "inbox result changed")
	}
	n, err := s.index.MarkInbox(ctx, v.LogicalID, v.Version, v.Read)
	if errors.Is(err, catalog.ErrConflict) {
		return r, problem(proto.CodeConflict, "inbox result changed")
	}
	if err != nil {
		return r, problem(proto.CodeInternal, "cannot update inbox")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r = prior.item
	if r.Version != n.Version {
		r.Version, r.Read = n.Version, n.Read
		if n.Read {
			delete(s.inbox, v.LogicalID)
			// Retain a bounded set of volatile summaries for undo. The CAS
			// token survives eviction and restart in the catalog.
			if len(s.readInbox) >= 128 {
				for id := range s.readInbox {
					delete(s.readInbox, id)
					break
				}
			}
			maputil.Put(&s.readInbox, v.LogicalID, inboxResult{op: n.Operation, item: r})
		} else {
			delete(s.readInbox, v.LogicalID)
			maputil.Put(&s.inbox, v.LogicalID, inboxResult{op: n.Operation, item: r})
		}
		s.broadcastLiveLocked()
	}
	return r, nil
}
