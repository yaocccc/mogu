package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend"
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
	OperationID  string `json:"operationId"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	NotDelivered bool   `json:"notDelivered,omitempty"`
	Summary      string `json:"summary,omitempty"`
}

func delegateSummary(text string) string {
	const limit = 2048
	text = strings.TrimSpace(noticeText("assistant", text))
	if len(text) <= limit {
		return text
	}
	return previewPrefix(text, limit-len("…"))
}

func (s *Server) listSubagents(ctx context.Context, parent string) (subagentList, error) {
	children, err := s.index.Subagents(ctx, parent)
	if err != nil {
		return subagentList{}, err
	}
	out := subagentList{Subagents: make([]subagentInfo, len(children))}
	identities := s.backendIdentities()
	type catalogKey struct{ instance, cwd string }
	directories := make(map[catalogKey]routeDirectory)
	for n, child := range children {
		op, err := s.index.LastDelegation(ctx, child.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return subagentList{}, err
		}
		ref := child.Native
		row := &out.Subagents[n]
		*row = subagentInfo{LogicalID: child.ID, Title: child.Name, Cwd: child.CWD, Status: proto.StatusIdle, Backend: ref.Instance}
		if op.ID != "" {
			row.LastDispatch = &delegateDispatch{OperationID: op.ID, State: op.State, Reason: op.Reason, NotDelivered: op.NotDelivered}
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
				m := &h.snapshot.Meta
				// A native reroute changes the effective model, not the selection.
				model := m.Model.ID
				if model == "" && m.ActiveRoute != "" && m.ActiveRoute == h.routes.runModel.RouteID {
					model = h.routes.runModel.Model
				}
				return delegateSnapshot(m.Title, model, h.state.Items, op.ResultDigest != "")
			})
			if ok {
				s.applyDelegateView(row, live, op.ResultDigest)
			}
		}
		needSummary := op.ResultDigest != "" && row.LastDispatch.Summary == ""
		if row.Model != "" && !needSummary {
			continue
		}
		source, availability := describeRef(ref, identities)
		if availability != "available" {
			continue
		}
		i, _ := s.backends.Lookup(source)
		if _, projected := i.Driver.(projectedReader); projected || needSummary {
			prep := session.SnapshotPreparation{DeferLargeItems: 1}
			if row.Model == "" && backend.ProjectionFor(ref.Key.Kind).RecordedContext {
				// Only a whole-owner preview can infer the last assistant model.
				prep = session.WholeRoutePreparation(ref.Key, nil).WithDeferLargeItems(1)
			}
			if span, err := readRouteSpan(ctx, i.Driver, ref.Key, driver.Span{}, prep); err == nil {
				s.applyDelegateView(row, delegateSnapshot(span.Name, span.Model.ID, span.Items, needSummary), op.ResultDigest)
			}
		}
		// Native history can omit the model, e.g. after an interrupted turn.
		if row.Model == "" {
			route, _, err := s.confirmedAgentSettings(ctx, child.ID, ref.Key)
			if errors.Is(err, sql.ErrNoRows) {
				route, _, err = initialAgentSettings(op)
			}
			if err == nil && route != "" {
				key := catalogKey{source, child.CWD}
				dir, ok := directories[key]
				if !ok {
					dir, _ = s.catalogFor(ctx, child.CWD, "", nil, source)
					directories[key] = dir
				}
				model, _ := findInRoutes(dir.rows, route, "")
				row.Model = model.Model
			}
		}
	}
	return out, ctx.Err()
}

type delegateView struct {
	title   string
	model   string
	replies []string
}

// Copy immutable text references only; sanitization and matching run off actor.
func delegateSnapshot(title, model string, items []session.Item, needSummary bool) delegateView {
	v := delegateView{title: title, model: model}
	if needSummary {
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].Role == "assistant" && items[i].Text != "" {
				v.replies = append(v.replies, items[i].Text)
			}
		}
	}
	return v
}

func (s *Server) applyDelegateView(row *subagentInfo, v delegateView, digest string) {
	row.Title = cmp.Or(row.Title, v.title)
	row.Model = cmp.Or(row.Model, v.model)
	// A later user turn can never supply a missing dispatch result.
	for _, reply := range v.replies {
		text := delegateSummary(reply)
		if string(s.index.Digest([]byte(text))) == digest {
			row.LastDispatch.Summary = text
			return
		}
	}
}
