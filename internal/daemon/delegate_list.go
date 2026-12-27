package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

type subagentList struct {
	Subagents []subagentInfo `json:"subagents"`
}

type subagentInfo struct {
	LogicalID    string            `json:"logicalId"`
	Title        string            `json:"title"`
	Model        string            `json:"model"`
	Cwd          string            `json:"cwd"`
	Status       proto.Status      `json:"status"`
	Backend      string            `json:"backend"`
	LastDispatch *delegateDispatch `json:"lastDispatch,omitempty"`
}

type delegateDispatch struct {
	OperationID string `json:"operationId"`
	State       string `json:"state"`
	Reason      string `json:"reason,omitempty"`
	Summary     string `json:"summary,omitempty"`
}

func delegateSummary(text string) string {
	const limit = 2048
	text = strings.TrimSpace(noticeText("assistant", text))
	if len(text) <= limit {
		return text
	}
	n := limit - len("…")
	for !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n] + "…"
}

func (s *Server) listSubagents(ctx context.Context, parent string) (subagentList, error) {
	children, err := s.index.Subagents(ctx, parent)
	if err != nil {
		return subagentList{}, err
	}
	out := subagentList{Subagents: make([]subagentInfo, 0, len(children))}
	identities := s.backendIdentities()
	for _, child := range children {
		op, err := s.index.LastDelegation(ctx, child.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return subagentList{}, err
		}
		ref, err := s.index.NativeRef(ctx, child.ID)
		if err != nil {
			return subagentList{}, err
		}
		row := subagentInfo{LogicalID: child.ID, Title: child.Name, Cwd: child.CWD, Status: proto.StatusIdle, Backend: ref.Instance}
		if op.ID != "" {
			row.LastDispatch = &delegateDispatch{OperationID: op.ID, State: op.State, Reason: op.Reason}
		}
		s.mu.Lock()
		h := s.recoveryHandleLocked(child.ID)
		if h != nil {
			row.Status = cmp.Or(h.listed.Status, row.Status)
			row.Backend = cmp.Or(h.listed.BackendID, row.Backend)
		}
		s.mu.Unlock()
		if h != nil {
			live, ok := askActor(ctx, h, func() delegateView {
				model := h.state.Model.ID
				for _, route := range h.routes.catalog {
					if route.RouteID == h.routes.active {
						model = route.Model
						break
					}
				}
				return delegateSnapshot(model, h.state.Items, op.ResultDigest)
			})
			if ok {
				s.applyDelegateView(&row, live, op)
			}
		}
		if row.Model == "" || op.ResultDigest != "" && row.LastDispatch.Summary == "" {
			if source, availability := describeRef(ref, identities); availability == "available" {
				i, _ := s.backends.Lookup(source)
				prep := session.SnapshotPreparation{DeferLargeItems: 1}
				if span, err := readRouteSpan(ctx, i.Driver, ref.Key, driver.Span{}, prep); err == nil {
					s.applyDelegateView(&row, delegateSnapshot(span.Model.ID, span.Items, op.ResultDigest), op)
				}
			}
		}
		row.Model = cmp.Or(row.Model, op.Route)
		out.Subagents = append(out.Subagents, row)
	}
	return out, ctx.Err()
}

type delegateView struct {
	model   string
	replies []string
}

// Copy immutable text references only; sanitization and matching run off actor.
func delegateSnapshot(model string, items []session.Item, digest string) delegateView {
	v := delegateView{model: model}
	if digest != "" {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Role == "assistant" && items[i].Text != "" {
				v.replies = append(v.replies, items[i].Text)
			}
		}
	}
	return v
}

func (s *Server) applyDelegateView(row *subagentInfo, v delegateView, op catalog.Operation) {
	row.Model = cmp.Or(row.Model, v.model)
	// A later user turn can never supply a missing dispatch result.
	for _, reply := range v.replies {
		text := delegateSummary(reply)
		if string(s.index.Digest([]byte(text))) == op.ResultDigest {
			row.LastDispatch.Summary = text
			return
		}
	}
}
