package codex

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func newCmdBinding() *binding {
	return &binding{
		c:        &rpc.Client{},
		src:      driver.Source{Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}},
		active:   "turn-1",
		events:   make(chan driver.Event, 8),
		done:     make(chan struct{}),
		pumpDone: make(chan struct{}),
		wake:     make(chan struct{}),
		items:    map[string]streamItem{},
		files:    map[string]*fileScope{},
		dialogs:  map[string]*pendingDialog{},
	}
}

func TestCommandsMapBoundedAndCleaned(t *testing.T) {
	t.Parallel()
	b := newCmdBinding()
	send := func(method, threadID, turnID, itemID, status string) {
		t.Helper()
		body := `{"threadId":"` + threadID + `","turnId":"` + turnID + `","item":{"type":"commandExecution","id":"` + itemID + `","command":"demo","status":"` + status + `"}}`
		require.That(t, b.event(rpc.Event{Method: method, Params: json.RawMessage(body)}), "event failed", method, itemID)
	}

	// Already-terminal item/started must not leave an orphaned active entry.
	send("item/started", "other", "t0", "already-done", "completed")
	require.That(t, len(b.commands) == 0 && !b.commandsOverflow, len(b.commands))

	// Running background command survives until matching item/completed, then releases map.
	send("item/started", "other", "t1", "bg-1", "inProgress")
	require.That(t, len(b.commands) == 1)
	send("item/completed", "other", "t1", "bg-1", "completed")
	require.That(t, len(b.commands) == 0 && b.commands == nil, "commands map not released when empty")

	// Exceeding maxTrackedCommands caps size and latches fail-closed overflow even after completion.
	for i := range maxTrackedCommands + 25 {
		send("item/started", "other", "t2", "cmd-"+strconv.Itoa(i), "inProgress")
	}
	require.That(t, len(b.commands) == maxTrackedCommands && b.commandsOverflow, len(b.commands), b.commandsOverflow)
	for i := range maxTrackedCommands {
		send("item/completed", "other", "t2", "cmd-"+strconv.Itoa(i), "completed")
	}
	require.That(t, len(b.commands) == 0 && b.commands == nil && b.commandsOverflow, len(b.commands), b.commandsOverflow)
}

func TestCommandsClearedOnSessionExit(t *testing.T) {
	t.Parallel()
	b := newCmdBinding()
	b.commands = map[[3]string]bool{{"thread", "turn-1", "orphan"}: true}
	close(b.done)
	b.pump()
	require.That(t, len(b.commands) == 0 && b.commands == nil, "commands not cleaned on session exit")
}
