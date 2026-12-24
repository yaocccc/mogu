package agy

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestNonConfigNotificationsDoNotCauseSpuriousSettingsUnconfirmed(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	c := &client{in: writer, gate: make(chan struct{}, 1), pending: make(map[uint64]chan rpcResponse)}
	c.gate <- struct{}{}
	b := newBinding(nil, c, driver.Source{}, "s", []byte(`{"configOptions":[{"id":"model","currentValue":"a","options":[{"value":"a"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high"}]}]}`), 0)

	// Non-config notifications arriving before applySettings (e.g. during Open
	// before pumpLoop starts) must not trigger spurious ErrSettingsUnconfirmed.
	for _, update := range []string{
		`{"sessionUpdate":"available_commands_update","availableCommands":[]}`,
		`{"sessionUpdate":"usage_update","used":100,"size":1000}`,
		`{"sessionUpdate":"session_info_update","title":"Demo"}`,
	} {
		if err := c.handleFrame([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":` + update + `}}`)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := b.applySettings(t.Context(), "antigravity", "a", "high", false); err != nil {
		t.Fatalf("applySettings failed spuriously after non-config updates: %v", err)
	}

	// Non-config notification arriving during ConfirmSettings right before prompt
	// write must not reject the prompt either.
	sub, err := b.StartRequest(t.Context(), driver.Input{
		Model: "a", Thinking: "high", Text: "must be written",
		ConfirmSettings: func(context.Context, string) error {
			return c.handleFrame([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"usage_update","used":200,"size":1000}}}`))
		},
	}, nil)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest rejected spuriously after usage_update: state=%v err=%v", sub.State, err)
	}
	close(c.pending[c.next])
	<-sub.Done
	writer.Close()
	data, readErr := io.ReadAll(reader)
	if readErr != nil || len(data) == 0 {
		t.Fatalf("expected prompt frame written, len=%d readErr=%v", len(data), readErr)
	}
}

func TestQueuedConfigUpdateDrainedBeforeApplySettings(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()

	c := &client{
		in:       writer,
		gate:     make(chan struct{}, 1),
		events:   make(chan rpcEvent, 8),
		done:     make(chan struct{}),
		discard:  make(chan struct{}),
		wake:     make(chan struct{}, 1),
		pending:  map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{},
	}
	c.gate <- struct{}{}
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		c.pumpLoop()
	}()
	defer func() {
		close(c.discard)
		<-pumpDone
	}()

	b := newBinding(nil, c, driver.Source{}, "s", []byte(`{"configOptions":[{"id":"model","currentValue":"a","options":[{"value":"a"},{"value":"b"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"high"}]}]}`), 0)
	b.start("")
	defer func() {
		close(b.closingCh)
		<-b.pumpDone
	}()

	// Queue a config_option_update that confirms model=a, thought_level=low.
	if err := c.handleFrame([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"a","options":[{"value":"a"},{"value":"b"}]},{"id":"thought_level","currentValue":"low","options":[{"value":"low"},{"value":"high"}]}]}}}`)); err != nil {
		t.Fatal(err)
	}

	// StartRequest requesting (a, low) must drain the queued config_option_update
	// before applySettings reads current config, avoiding spurious ErrSettingsUnconfirmed.
	sub, err := b.StartRequest(t.Context(), driver.Input{Model: "a", Thinking: "low", Text: "ok"}, nil)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest did not drain queued config_option_update: state=%v err=%v", sub.State, err)
	}
	close(c.pending[c.next])
	<-sub.Done
}

func TestModelsCacheDeepCloneCoalesceAndCancel(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	countFile := filepath.Join(base, "invocations")
	bin := filepath.Join(base, "fake-models")
	script := `#!/usr/bin/env python3
import os, sys, time
with open(os.environ["COUNT_FILE"], "a") as f:
    f.write("1\n")
time.sleep(0.08)
sys.stdout.write("gemini-4-neon-low   Gemini 4 Neon (Low)\n")
sys.stdout.write("gemini-4-neon-high  Gemini 4 Neon (High)\n")
sys.stdout.flush()
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COUNT_FILE", countFile)

	d, err := New(Config{Bin: bin, Root: root})
	if err != nil {
		t.Fatal(err)
	}

	// Launch 5 concurrent cold callers, canceling one caller early.
	// Coalescing must run `agy models` exactly once and not fail the other 4 callers.
	var wg sync.WaitGroup
	var okCount atomic.Int32
	results := make([][]driver.RouteModel, 4)
	cancelCtx, cancelOne := context.WithTimeout(t.Context(), 15*time.Millisecond)
	defer cancelOne()
	wg.Add(5)
	go func() {
		defer wg.Done()
		if _, err := d.Models(cancelCtx, ""); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("canceled caller got %v want DeadlineExceeded", err)
		}
	}()
	for i := range 4 {
		go func(idx int) {
			defer wg.Done()
			rows, err := d.Models(t.Context(), "")
			if err != nil {
				t.Errorf("caller %d failed: %v", idx, err)
				return
			}
			results[idx] = rows
			okCount.Add(1)
		}(i)
	}
	wg.Wait()
	if okCount.Load() != 4 {
		t.Fatalf("expected 4 succeeding coalesced callers, got %d", okCount.Load())
	}
	rawCount, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	if lines := len(slices.DeleteFunc(strings.Split(string(rawCount), "\n"), func(s string) bool { return s == "" })); lines != 1 {
		t.Fatalf("expected 1 coalesced agy models invocation, got %d", lines)
	}

	// Mutating returned Thinking slice must not corrupt cached copy or sibling results.
	results[0][0].Thinking[0] = "MUTATED"
	if results[1][0].Thinking[0] != "low" {
		t.Fatalf("aliased Thinking slice across concurrent callers: %+v", results[1][0].Thinking)
	}
	cached, err := d.Models(t.Context(), "")
	if err != nil || !slices.Equal(cached[0].Thinking, []string{"low", "high"}) {
		t.Fatalf("cache was corrupted by caller mutation: %+v err=%v", cached, err)
	}
}
