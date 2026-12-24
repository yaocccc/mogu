package agy

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestColdModelsAlignedColumns(t *testing.T) {
	const output = `Fetching available models...
Warning:  waiting for catalog
gemini-4-neon-high            Gemini Neon (High)
gemini-4-neon-xhigh           Gemini Neon (XHigh)
gemini-4-neon-low             Gemini Neon (Low)
gemini-pro-orchestrator-neon  Orchestrator (Neon)
gemini-pro-orchestrator       Orchestrator (Carbon)
claude-opus-5-5-low           Claude Opus 5.5 (Low)
`
	rows, err := parseModelsOutput([]byte(output), "Orchestrator (Neon)")
	if err != nil || len(rows) != 4 {
		t.Fatalf("aligned catalog: %+v, %v", rows, err)
	}
	if rows[0].ID != "gemini-4-neon" || rows[0].Name != "Gemini Neon" ||
		!slices.Equal(rows[0].Thinking, []string{"low", "high", "xhigh"}) ||
		rows[1].ID != "gemini-pro-orchestrator-neon" || !rows[1].Default || len(rows[1].Thinking) != 0 ||
		rows[2].ID != "gemini-pro-orchestrator" || rows[2].Name != "Orchestrator (Carbon)" ||
		rows[3].ID != "claude-opus-5-5" || rows[3].Name != "Claude Opus 5.5" {
		t.Fatalf("incorrect model folding: %+v", rows)
	}
}

func TestColdModelsNeedKnownDefault(t *testing.T) {
	for _, preferred := range []string{"", "missing"} {
		rows, err := parseModelsOutput([]byte("a\tA\nb\tB\n"), preferred)
		if err != nil || len(rows) != 2 || rows[0].Default || rows[1].Default {
			t.Fatalf("preferred=%q: rows=%+v err=%v", preferred, rows, err)
		}
	}
}

func TestConfigWireOrder(t *testing.T) {
	cs := newConfigState()
	model := func(id string) []configOption { return []configOption{{ID: "model", CurrentValue: id}} }
	cs.applyConfigOptions(model("new"), 1, "")
	if cs.applyConfigOptions(model("old"), 0, "model") {
		t.Fatal("late setter reply superseded a newer notification")
	}
	if got, _, _, _, _ := cs.current(); got != "new" {
		t.Fatalf("active model = %q, want new", got)
	}
	// A reply tagged with the last notification's sequence follows it.
	if !cs.applyConfigOptions(model("latest"), 1, "model") || cs.applyConfigOptions(model("stale"), 1, "") {
		t.Fatal("reply must supersede the notification preceding it")
	}
}

func TestIncompleteConfigSnapshot(t *testing.T) {
	cs := newConfigState()
	cs.applySessionResult([]byte(`{"configOptions":[
		{"id":"model","currentValue":"a","options":[{"value":"a"}]},
		{"id":"thought_level","currentValue":"high","options":[{"value":"high"}]}]}`), 1)
	// A model change is queued at seq 2. The later thinking reply runs
	// first, but cannot certify the old model on behalf of the new one.
	accepted := cs.applyConfigOptions([]configOption{{ID: "thought_level", CurrentValue: "low"}}, 2, "thought_level")
	cs.applyConfigOptions([]configOption{{ID: "model", CurrentValue: "b"}}, 2, "")
	if _, _, _, _, uncertain := cs.current(); accepted || !uncertain {
		t.Fatalf("partial reply reused the old model: accepted=%t uncertain=%t", accepted, uncertain)
	}
	rows, err := cs.liveModels()
	if err != nil || len(rows) != 1 || rows[0].Default || len(rows[0].Thinking) != 1 || rows[0].Thinking[0] != "high" {
		t.Fatalf("partial reply changed the last verified levels: %+v err=%v", rows, err)
	}
}

func TestConfigChangedBeforePromptWrite(t *testing.T) {
	const changed = `[{"id":"model","currentValue":"b"}]`
	t.Run("queued", func(t *testing.T) { testConfigChangedBeforeWrite(t, changed, false) })
	t.Run("applied", func(t *testing.T) { testConfigChangedBeforeWrite(t, changed, true) })
	t.Run("empty", func(t *testing.T) { testConfigChangedBeforeWrite(t, "[]", true) })
}

func testConfigChangedBeforeWrite(t *testing.T, opts string, apply bool) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	c := &client{in: writer, gate: make(chan struct{}, 1), pending: make(map[uint64]chan rpcResponse)}
	c.gate <- struct{}{}
	b := newBinding(nil, c, driver.Source{}, "s", []byte(`{"configOptions":[{"id":"model","currentValue":"a"}]}`), 0)
	sub, err := b.StartRequest(t.Context(), driver.Input{
		Model: "a", Text: "must not be written",
		ConfirmSettings: func(context.Context, string) error {
			if err := c.handleFrame([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"config_option_update","configOptions":` + opts + `}}}`)); err != nil {
				t.Fatal(err)
			}
			if apply {
				b.handleRPCEvent(c.queue[0])
				b.markHandled(c.queue[0].Seq)
			}
			return nil
		},
	}, nil)
	writer.Close()
	if sub.Done != nil {
		close(c.pending[c.next])
		<-sub.Done
	}
	data, readErr := io.ReadAll(reader)
	if readErr != nil || len(data) != 0 || !errors.Is(err, driver.ErrSettingsUnconfirmed) || sub.State != driver.RequestNotWritten {
		t.Fatalf("state=%v err=%v written=%d readErr=%v", sub.State, err, len(data), readErr)
	}
}
