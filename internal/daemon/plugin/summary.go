package plugin

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
)

// Summary is either a rendered, read-only card or a host-compiled source.
// Source cards carry only their qualified ID and title; tool data stays in the host.
type Summary struct {
	Card
	Source ToolView
}

type summaryRegistration struct {
	Summary
	render    *lua.LFunction
	emptyText string
	countRows bool
}

func summaryLine(v lua.LValue) (string, bool) {
	text, ok := inlineText(v, 128, false)
	return text, ok && strings.TrimSpace(text) != ""
}

func (v *vm) registerSummary(validate ToolViewValidator) lua.LGFunction {
	return func(L *lua.LState) int {
		name := L.CheckString(1)
		spec := L.CheckTable(2)
		title, ok := summaryLine(spec.RawGetString("title"))
		if !v.registering || L.GetTop() != 2 || !validName.MatchString(name) || !ok {
			L.RaiseError("invalid summary registration")
		}
		var registration summaryRegistration
		spec.ForEach(func(k, value lua.LValue) {
			switch k {
			case lua.LString("title"), lua.LString("render"), lua.LString("source"):
			case lua.LString("emptyText"):
				text, ok := summaryLine(value)
				if !ok {
					L.RaiseError("invalid summary emptyText")
				}
				registration.emptyText = text
			case lua.LString("countRows"):
				count, ok := value.(lua.LBool)
				if !ok {
					L.RaiseError("invalid summary countRows")
				}
				registration.countRows = bool(count)
			default:
				L.RaiseError("invalid summary option")
			}
		})
		render, source := spec.RawGetString("render"), spec.RawGetString("source")
		fn, _ := render.(*lua.LFunction)
		table, _ := source.(*lua.LTable)
		if (render == lua.LNil) == (source == lua.LNil) || fn == nil && table == nil {
			L.RaiseError("expected a summary renderer or source")
		}
		if table != nil && v.noToolViews {
			return 0
		}
		if len(v.summaries) >= 8 {
			L.RaiseError("too many summaries")
		}
		id := v.id + "." + name
		for _, r := range v.summaries {
			if r.ID == id {
				L.RaiseError("duplicate summary")
			}
		}
		registration.Card = Card{ID: id, Title: title}
		registration.render = fn
		if table != nil {
			registration.Source = v.compileToolView("summary", table, validate)
		}
		v.summaries = append(v.summaries, registration)
		return 0
	}
}

func (v *vm) hasSummaryRenderer() bool {
	return slices.ContainsFunc(v.summaries, func(r summaryRegistration) bool { return r.render != nil })
}

// SetSummaryChanged installs a lightweight invalidation hook before the first
// load. It runs asynchronously, outside the manager lock and VM worker.
func (m *Manager) SetSummaryChanged(changed func()) {
	m.summaryChanged = changed
}

// Leave time in the host request for evaluating sources and sending the reply.
const summaryRenderBudget = 500 * time.Millisecond

// Summaries reads one host-projected SnapshotSession. Only callback cards
// queue work; a busy VM cannot suppress its sources or stall other workers.
func (m *Manager) Summaries(ctx context.Context, logicalID string, session json.RawMessage) ([]Summary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	active, generation, genCancel := maps.Clone(m.active), m.generation, m.genCancel
	m.mu.RUnlock()
	if active == nil {
		return nil, errClosed
	}
	data, _ := commandSnapshot(session, "")
	renderCtx, cancel := context.WithTimeout(ctx, summaryRenderBudget)
	defer cancel()
	// Each worker sends at most once, even if collection has already stopped.
	replies := make(chan []Summary, len(active))
	var pending int
	var out []Summary
	for _, p := range active {
		for _, r := range p.summaries {
			if r.Source != nil {
				out = append(out, r.Summary)
			}
		}
		if !p.hasSummaryRenderer() {
			continue
		}
		select {
		case p.jobs <- job{ctx: renderCtx, args: logicalID, snapshot: data, summary: replies}:
			pending++
		default:
		}
	}

collect:
	for range pending {
		select {
		case cards := <-replies:
			out = append(out, cards...)
		case <-genCancel:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, errClosed
		case <-renderCtx.Done():
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// The deadline and completed replies may be ready together.
			for range len(replies) {
				out = append(out, (<-replies)...)
			}
			break collect
		}
	}
	// Apply the combined display budget in ID order, not worker finish order.
	slices.SortFunc(out, func(a, b Summary) int { return strings.Compare(a.ID, b.ID) })
	remaining := maxOpenBytes
	cards := out[:0]
	for _, s := range out {
		size := len(s.ID) + len(s.Title) + len(s.Text) + len(s.Blocks)
		if size <= remaining {
			cards = append(cards, s)
			remaining -= size
		}
	}
	// A source-only VM or an early responder can retire while we wait.
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active == nil || m.generation != generation {
		return nil, errClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return cards, nil
}

func (v *vm) renderSummaries(j job) []Summary {
	var cards []Summary
	for _, r := range v.summaries {
		if r.render == nil || j.ctx.Err() != nil {
			continue
		}
		// A fresh context and execution budget isolate each callback. Use
		// dashboard limits but no VM/bindings, so even nested clicks fail.
		p := blockParser{area: dashboard, card: r.Card}
		err := v.execute(j.ctx, func() error {
			session, err := jsonTable(v.L, j.snapshot)
			if err != nil {
				return err
			}
			ctx := v.L.NewTable()
			ctx.RawSetString("logicalId", lua.LString(j.args))
			ctx.RawSetString("session", session)
			if err := v.call(r.render, 1, ctx); err != nil {
				return err
			}
			p.card.Blocks, err = p.parse(v.L.Get(-1))
			return err
		})
		if err == nil && p.card.Blocks != "" {
			cards = append(cards, Summary{Card: p.card})
		}
	}
	return cards
}
