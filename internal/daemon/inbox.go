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
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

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
	// context. Leave those details in the conversation.
	return inboxText(d.Title)
}

// Visible prompts are in presentation order, including ties in Created.
// A hidden manual claim still waits for delivery, but is not actionable.
func (s *sessionInteraction) inboxWaiting() (int64, string, bool) {
	if len(s.visible) != 0 {
		d := slices.MinFunc(s.visible, func(a, b proto.Dialog) int {
			return cmp.Compare(a.Created, b.Created)
		})
		return d.Created, inboxQuestion(d), true
	}
	var at int64
	var waiting bool
	for _, r := range s.dialogs {
		if r.manualReply && r.phase == dialogClaimed && (!waiting || r.view.Created < at) {
			at, waiting = r.view.Created, true
		}
	}
	return at, "", waiting
}

// Waiting replaces the visible timestamp, but must not reset the running
// clock (including the daemon fallback when no native start is available).
type inboxActivity struct {
	proto.InboxItem
	workingAt int64
}

// Only live metadata and the current question participate, never a reply.
func liveInbox(i proto.SessionInfo, dialogs *sessionInteraction, prev inboxActivity) inboxActivity {
	if i.Hidden || !running(i.Phase) {
		return inboxActivity{}
	}
	r := proto.InboxItem{
		LogicalID: i.LogicalID, Session: i.Session, Title: inboxTitle(cmp.Or(i.Name, i.Title), cmp.Or(i.LogicalID, i.Session)),
		Cwd: i.Cwd, ProjectCwd: i.ProjectCwd, BackendID: cmp.Or(i.Source, i.BackendID),
	}
	at, question, waiting := dialogs.inboxWaiting()
	switch {
	case waiting:
		r.Kind, r.At, r.Summary = "waiting", at, question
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
			r = s.inbox[i.LogicalID]
			if r.Kind == "" {
				continue
			}
			r.Title, r.Session = inboxTitle(cmp.Or(i.Name, i.Title, r.Title), i.LogicalID), i.Session
		}
		seen[i.LogicalID] = true
		rows = append(rows, r)
	}
	for id, r := range s.inbox {
		if !seen[id] {
			rows = append(rows, r)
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
	s.inbox = make(map[string]proto.InboxItem, len(rows))
	for _, v := range rows {
		s.inbox[v.ID] = projectedResult(v)
	}
	return nil
}

func inboxTitle(title, id string) string {
	if name := driver.DisplayTitle(title, "").Name; name != "" {
		return name
	}
	return "Session " + id[:min(8, len(id))]
}

func projectedResult(v catalog.InboxResult) proto.InboxItem {
	if v.Read {
		return proto.InboxItem{}
	}
	r := proto.InboxItem{
		LogicalID: v.ID, Title: inboxTitle(v.Title, v.ID), Cwd: v.Cwd, ProjectCwd: v.ProjectCwd, BackendID: v.Instance,
		Kind: v.Kind, At: v.At, Version: v.Version, Manual: v.Manual,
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
	return r
}

// Serialize publication with manual marks, including the catalog read, but
// never hold the server's peer/handle mutex over a disk operation.
func (s *Server) refreshInbox(id string) {
	if id == "" || s.index == nil {
		return
	}
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	rows, err := s.index.Inbox(s.ctx, id)
	if err != nil {
		return
	}
	var item proto.InboxItem
	if len(rows) != 0 {
		item = projectedResult(rows[0])
	}
	s.setInbox(id, item)
}

func (s *Server) clearInbox(id string) {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	s.setInbox(id, proto.InboxItem{})
}

func (s *Server) setInbox(id string, item proto.InboxItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inbox[id] == item {
		return
	}
	if item.Kind == "" {
		delete(s.inbox, id)
	} else {
		maputil.Put(&s.inbox, id, item)
	}
	// A live task masks the result until the handle's next transition.
	if h := s.byLogical[id]; h != nil && (h.listedTask.Kind != "" || running(h.listed.Phase) && h.listed.Hidden) {
		return
	}
	s.broadcastLiveLocked()
}

func (s *Server) markInbox(ctx context.Context, v proto.InboxMarkParams) error {
	if v.LogicalID == "" || v.Version == "" {
		return problem(proto.CodeBadRequest, "logicalId and version required")
	}
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	r, err := s.index.MarkInbox(ctx, v.LogicalID, v.Version, v.Unread)
	if errors.Is(err, catalog.ErrConflict) {
		return problem(proto.CodeConflict, "inbox result changed")
	}
	if err != nil {
		return problem(proto.CodeInternal, "cannot update inbox")
	}
	s.setInbox(v.LogicalID, projectedResult(r))
	return nil
}
