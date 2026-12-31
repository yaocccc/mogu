package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

type subagentList struct {
	Subagents []subagentInfo `json:"subagents"`
	Receipt   *agentReceipt  `json:"receipt,omitempty"`
}

// Receipt recovery must not open a writer, read history or clear a fence.
func (s *Server) delegatedReceipt(ctx context.Context, parent, id string) (subagentList, error) {
	op, err := s.index.DelegatedOperation(ctx, parent, id)
	if errors.Is(err, sql.ErrNoRows) {
		return subagentList{}, catalog.ErrOwnership
	}
	if err != nil {
		return subagentList{}, err
	}
	r := receiptOf(op)
	r.RouteID, r.NativeReceipt, r.Thinking = "", "", ""
	return subagentList{Subagents: []subagentInfo{}, Receipt: &r}, nil
}

type subagentInfo struct {
	LogicalID    string            `json:"logicalId"`
	Title        string            `json:"title"`
	Model        string            `json:"model"`
	Cwd          string            `json:"cwd"`
	Status       proto.Status      `json:"status"`
	Backend      string            `json:"backend"`
	Archived     bool              `json:"archived,omitempty"`
	Pending      bool              `json:"pending,omitempty"`
	LastDispatch *delegateDispatch `json:"lastDispatch,omitempty"`
}

type delegateDispatch struct {
	OperationID      string `json:"operationId"`
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
	NotDelivered     bool   `json:"notDelivered,omitempty"`
	Summary          string `json:"summary,omitempty"`
	SummaryTruncated bool   `json:"summaryTruncated,omitempty"`
}

// The digest is over the original bounded summary, not the longer parent
// report. Keep the marker out of the digest so old results still match.
func delegateSummary(text string) (string, bool) {
	const limit = 2048
	if len(text) <= limit {
		return text, false
	}
	return previewPrefix(text, limit-len("…")), true
}

func (s *Server) listSubagents(ctx context.Context, parent string, in agentList) (subagentList, error) {
	if in.OperationID != nil {
		if in.IncludeArchived != nil || in.LogicalID != nil || in.Compact != nil || strings.TrimSpace(*in.OperationID) == "" {
			return subagentList{}, errInvalidAgentArguments
		}
		return s.delegatedReceipt(ctx, parent, *in.OperationID)
	}
	if in.LogicalID != nil && strings.TrimSpace(*in.LogicalID) == "" {
		return subagentList{}, errInvalidAgentArguments
	}
	includeArchived := in.IncludeArchived != nil && *in.IncludeArchived
	compact := in.Compact != nil && *in.Compact
	children, err := s.index.Subagents(ctx, parent, in.LogicalID)
	if err != nil {
		return subagentList{}, err
	}
	out := subagentList{Subagents: make([]subagentInfo, 0, len(children))}
	var identities []backendIdentity
	if !compact {
		identities = s.backendIdentities()
	}
	type catalogKey struct{ instance, cwd string }
	directories := make(map[catalogKey]routeDirectory)
	for _, child := range children {
		s.mu.Lock()
		h := s.recoveryHandleLocked(child.ID)
		var live proto.SessionInfo
		if h != nil {
			live = h.listed
		}
		s.mu.Unlock()
		// LastDispatch describes only the latest delegated primary input. A
		// direct user turn or an older fenced delivery can still be outstanding.
		pending, err := s.index.HasOutstandingOperations(ctx, child.ID)
		if err != nil {
			return subagentList{}, err
		}
		if child.Hidden && !includeArchived && !pending && live.Status != proto.StatusWorking && live.Status != proto.StatusWaiting && live.Phase != proto.PhaseStarting {
			continue
		}
		op, err := s.index.LastDelegation(ctx, child.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return subagentList{}, err
		}
		ref := child.Native
		out.Subagents = append(out.Subagents, subagentInfo{
			LogicalID: child.ID, Title: child.Name, Cwd: child.CWD, Archived: child.Hidden, Pending: pending,
			Status: cmp.Or(live.Status, proto.StatusIdle), Backend: cmp.Or(live.BackendID, ref.Instance),
		})
		row := &out.Subagents[len(out.Subagents)-1]
		if op.ID != "" {
			row.LastDispatch = &delegateDispatch{OperationID: op.ID, State: op.State, Reason: op.Reason, NotDelivered: op.NotDelivered}
		}
		// Compact rows use only the index and published status. Even finding
		// a cold model can otherwise require a full native history scan.
		if compact {
			continue
		}
		if h != nil {
			live, ok := askActor(ctx, h, func() delegateView {
				m := &h.snapshot.Meta
				// A native reroute changes the effective model, not the selection.
				model := m.Model.ID
				if model == "" && m.ActiveRoute != "" && m.ActiveRoute == h.routes.runModel.RouteID {
					model = h.routes.runModel.Model
				}
				return delegateView{title: m.Title, model: model, items: h.snapshot.Items}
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
				s.applyDelegateView(row, delegateView{title: span.Name, model: span.Model.ID, items: span.Items}, op.ResultDigest)
			}
		}
		// Native history can omit the model, e.g. after an interrupted turn.
		if row.Model == "" {
			route, _, err := s.confirmedAgentSettings(ctx, child.ID, ref.Key)
			if errors.Is(err, sql.ErrNoRows) {
				route, err = op.Route, nil
			}
			if err == nil && route != "" {
				key := catalogKey{source, child.CWD}
				dir, ok := directories[key]
				if !ok {
					dir, _ = s.catalogFor(ctx, catalogQuery{cwd: child.CWD, only: source})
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
	title string
	model string
	items []session.Item // Immutable projection; scan outside the actor.
}

func (s *Server) applyDelegateView(row *subagentInfo, v delegateView, digest string) {
	row.Title = cmp.Or(row.Title, v.title)
	row.Model = cmp.Or(row.Model, v.model)
	if digest == "" || row.LastDispatch.Summary != "" {
		return
	}
	// A later user turn can never supply a missing dispatch result.
	for i := len(v.items) - 1; i >= 0; i-- {
		item := &v.items[i]
		if item.Role != "assistant" || item.Text == "" {
			continue
		}
		text, truncated := delegateSummary(delegateText(item.Text))
		if string(s.index.Digest([]byte(text))) == digest {
			row.LastDispatch.Summary = text
			row.LastDispatch.SummaryTruncated = truncated
			return
		}
	}
}
