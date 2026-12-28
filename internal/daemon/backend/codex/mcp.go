package codex

import (
	"context"
	"crypto/rand"
	"slices"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

type writerMCP struct {
	server string
	tools  []string
	inbox  questionnaire.Inbox
	revoke func()

	// Guarded by binding.mu. Calls belong only to the active turn.
	calls   map[string]*mcpCall
	stopped string
}

type mcpCall struct {
	input     *mcpInput
	requested bool
	accepting chan struct{}
	approved  bool
	cancel    context.CancelFunc // non-nil once the HTTP call has claimed this item
}

func (b *binding) DelegationTools() []string {
	var names []string
	for _, tool := range b.mcp.tools {
		if tool != "ask_question" {
			names = append(names, b.mcp.server+"/"+tool)
		}
	}
	return names
}

func (b *binding) installMCP(r driver.OpenRequest, config map[string]any) error {
	endpoint, token, revoke, err := r.IssueMCP(mcp.Grant{Ask: b.askMCP, Tools: r.MCPTools, Guard: b.guardMCP})
	if err != nil {
		return driver.ErrUnavailable
	}
	// Codex merges config tables by name. Do not overwrite or inherit any
	// user server's transport, credentials or stored tool approval choices.
	b.mcp = writerMCP{
		server: "mogu_" + rand.Text(), inbox: make(questionnaire.Inbox),
		tools:  slices.Concat([]string{"ask_question"}, r.MCPTools),
		revoke: sync.OnceFunc(revoke), calls: make(map[string]*mcpCall),
	}
	// Only the private stdio start/resume request carries the bearer.
	// No argv, inherited environment, config file or turn input changes.
	config["mcp_servers"] = map[string]any{
		b.mcp.server: map[string]any{
			"url": endpoint, "http_headers": map[string]string{"Authorization": "Bearer " + token},
			"enabled_tools": b.mcp.tools, "tool_timeout_sec": 24 * 60 * 60,
		},
	}
	return nil
}

func (b *binding) askMCP(ctx context.Context, session string, questions []mcp.Question) (mcp.Response, error) {
	ctx, cancel, err := b.guardMCP(ctx, "ask_question")
	if err != nil {
		return mcp.Response{}, err
	}
	defer cancel()
	return b.mcp.inbox.Ask(ctx, session, questions)
}

// The HTTP connection and the stdio notification stream are independent.
// An ownership read provides an ingress fence even if HTTP overtook the
// corresponding item/started. Never treat client-supplied _meta as a grant.
func (b *binding) guardMCP(ctx context.Context, name string) (context.Context, func(), error) {
	meta, raw := mcp.RequestInfo(ctx)
	// Codex 0.177.1 sends this object inside tools/call _meta, not as
	// an HTTP header. A call ID can be reused across turns.
	scope, _ := meta["x-codex-turn-metadata"].(map[string]any)
	turn, _ := scope["turn_id"].(string)
	id, _ := meta["callId"].(string)
	if !valid(id) || !valid(turn) {
		return nil, nil, driver.ErrNotFound
	}
	b.mu.Lock()
	live := !b.closed && !b.unknown && (b.sending || b.active == turn) && meta["threadId"] == b.src.Key.ID
	b.mu.Unlock()
	if !live {
		return nil, nil, driver.ErrNotFound
	}
	input := decodeMCPInput(name, raw, b.mcp.tools)
	if input == nil {
		return nil, nil, driver.ErrNotFound
	}
	probe, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if _, err := b.owned(probe); err != nil {
		return nil, nil, err
	}
	if err := b.drain(probe); err != nil {
		return nil, nil, err
	}
	b.mu.Lock()
	call := b.mcp.calls[id]
	// The server can start HTTP as soon as the accept frame is written,
	// before Answer has published the outcome. Never wait for user input.
	if call != nil && call.accepting != nil {
		done := call.accepting
		b.mu.Unlock()
		select {
		case <-done:
		case <-probe.Done():
			return nil, nil, probe.Err()
		}
		b.mu.Lock()
	}
	if b.closed || b.unknown || b.active != turn || call == nil || b.mcp.calls[id] != call || call.cancel != nil ||
		call.requested && !call.approved || *call.input != *input {
		b.mu.Unlock()
		return nil, nil, driver.ErrNotFound
	}
	ctx, cancel := context.WithCancel(ctx)
	call.cancel = cancel
	b.mu.Unlock()
	return ctx, cancel, nil
}

func (m *writerMCP) end(id string) {
	if call := m.calls[id]; call != nil {
		if call.cancel != nil {
			call.cancel()
		}
		delete(m.calls, id)
	}
}

func (m *writerMCP) stop(turn string) {
	m.stopped = turn
	for id := range m.calls {
		m.end(id)
	}
}

// The approval has no itemId. Only a unique, still-open native invocation
// of this writer's exact tool and arguments can be offered for one use.
func (b *binding) mcpApproval(raw []byte, p *params) (question, error) {
	thread, turn, input, ok := decodeMCPApproval(raw, b.mcp.server, b.mcp.tools)
	if !ok || thread != b.src.Key.ID || turn != b.active {
		return question{}, unsupported
	}
	var match *mcpCall
	for id, call := range b.mcp.calls {
		if *call.input == *input {
			if match != nil || call.requested || call.cancel != nil {
				return question{}, unsupported
			}
			match, p.ItemID = call, id
		}
	}
	if match == nil {
		return question{}, unsupported
	}
	p.ThreadID, p.TurnID = thread, turn
	match.requested = true
	if input.name != "ask_question" {
		return question{method: "confirm", title: "Allow Mogu " + input.name + " once?", message: "Codex wants to run this tool. Approval applies only to this invocation.", mcp: match}, nil
	}
	return question{method: "confirm", title: "Allow Mogu ask_question once?", message: "Codex wants to open a questionnaire. Approving this only opens the form; your answers are sent only when you submit them.", mcp: match}, nil
}

func (b *binding) answerMCP(ctx context.Context, a driver.Answer) error {
	if b.mcp.inbox == nil || a.Source != b.src {
		return driver.ErrNotFound
	}
	if err := b.d.scope.Check(b.src.Key); err != nil {
		b.mcp.revoke()
		return driver.ErrClosed
	}
	return b.mcp.inbox.Send(ctx, questionnaire.Command{Answer: &a}, b.done, b.c.Done())
}
