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
	if rows[0].ID != "gemini-4-neon" || rows[0].Name != "Gemini Neon" || !rows[0].Images ||
		!slices.Equal(rows[0].Thinking, []string{"low", "high", "xhigh"}) ||
		rows[1].ID != "gemini-pro-orchestrator-neon" || !rows[1].Default || !rows[1].Images || len(rows[1].Thinking) != 0 ||
		rows[2].ID != "gemini-pro-orchestrator" || rows[2].Name != "Orchestrator (Carbon)" || !rows[2].Images ||
		rows[3].ID != "claude-opus-5-5" || rows[3].Name != "Claude Opus 5.5" || !rows[3].Images {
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
	rows, err := cs.liveModels(true)
	if err != nil || len(rows) != 1 || rows[0].Default || !rows[0].Images || len(rows[0].Thinking) != 1 || rows[0].Thinking[0] != "high" {
		t.Fatalf("partial reply changed the last verified levels: %+v err=%v", rows, err)
	}
	noImg, err := cs.liveModels(false)
	if err != nil || len(noImg) != 1 || noImg[0].Images {
		t.Fatalf("liveModels(false) must clear Images: %+v err=%v", noImg, err)
	}
}

func TestParseAgentCapsPromptImageNegotiation(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{`{"promptCapabilities":{"image":true},"sessionCapabilities":{"resume":{}}}`, true},
		{`{"promptCapabilities":{"image":{}}}`, true},
		{`{"promptCapabilities":{"image":false}}`, false},
		{`{"sessionCapabilities":{"resume":{}}}`, false},
		{`invalid`, false},
	}
	for _, tc := range cases {
		if got := parseAgentCaps([]byte(tc.raw)).image; got != tc.want {
			t.Errorf("parseAgentCaps(%s).image = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestConfigChangedBeforePromptWrite(t *testing.T) {
	const changed = `[{"id":"model","currentValue":"b"}]`
	t.Run("queued", func(t *testing.T) { testConfigChangedBeforeWrite(t, changed, false) })
	t.Run("applied", func(t *testing.T) { testConfigChangedBeforeWrite(t, changed, true) })
	t.Run("empty", func(t *testing.T) { testConfigChangedBeforeWrite(t, "[]", true) })
}

func newPipeBinding(t *testing.T, initJSON string, startPump bool) (*client, *binding, *os.File, *os.File) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	c := &client{
		in: writer, gate: make(chan struct{}, 1), pending: map[uint64]chan rpcResponse{},
		requests: map[string]*rpcRequest{}, done: make(chan struct{}), discard: make(chan struct{}), wake: make(chan struct{}, 1),
	}
	c.gate <- struct{}{}
	b := newBinding(nil, c, driver.Source{}, "s", []byte(initJSON), 0)
	if startPump {
		c.events = make(chan rpcEvent, 8)
		pumpDone := make(chan struct{})
		go func() { defer close(pumpDone); c.pumpLoop() }()
		b.start("")
		t.Cleanup(func() {
			close(b.closingCh)
			<-b.pumpDone
			close(c.discard)
			<-pumpDone
		})
	}
	return c, b, reader, writer
}

func sessionUpdateFrame(update string) []byte {
	return []byte(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":` + update + `}}`)
}

func testConfigChangedBeforeWrite(t *testing.T, opts string, apply bool) {
	c, b, reader, writer := newPipeBinding(t, `{"configOptions":[{"id":"model","currentValue":"a"}]}`, false)
	sub, err := b.StartRequest(t.Context(), driver.Input{
		Model: "a", Text: "must not be written",
		ConfirmSettings: func(context.Context, string) error {
			if err := c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"config_option_update","configOptions":` + opts + `}`)); err != nil {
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
	const initCfg = `{"configOptions":[{"id":"model","currentValue":"a","options":[{"value":"a"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"high"}]}]}`
	c, b, reader, writer := newPipeBinding(t, initCfg, false)

	// Non-config notifications arriving before applySettings must not trigger ErrSettingsUnconfirmed.
	for _, update := range []string{
		`{"sessionUpdate":"available_commands_update","availableCommands":[]}`,
		`{"sessionUpdate":"usage_update","used":100,"size":1000}`,
		`{"sessionUpdate":"session_info_update","title":"Demo"}`,
	} {
		if err := c.handleFrame(sessionUpdateFrame(update)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := b.applySettings(t.Context(), "antigravity", "a", "high", false); err != nil {
		t.Fatalf("applySettings failed spuriously after non-config updates: %v", err)
	}

	// Non-config notification arriving during ConfirmSettings must not reject the prompt either.
	sub, err := b.StartRequest(t.Context(), driver.Input{
		Model: "a", Thinking: "high", Text: "must be written",
		ConfirmSettings: func(context.Context, string) error {
			return c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"usage_update","used":200,"size":1000}`))
		},
	}, nil)
	if err != nil || sub.State != driver.RequestPending {
		t.Fatalf("StartRequest rejected spuriously after usage_update: state=%v err=%v", sub.State, err)
	}
	close(c.pending[c.next])
	<-sub.Done
	writer.Close()
	if data, readErr := io.ReadAll(reader); readErr != nil || len(data) == 0 {
		t.Fatalf("expected prompt frame written, len=%d readErr=%v", len(data), readErr)
	}
}

func TestQueuedConfigUpdateDrainedBeforeApplySettings(t *testing.T) {
	const initCfg = `{"configOptions":[{"id":"model","currentValue":"a","options":[{"value":"a"},{"value":"b"}]},{"id":"thought_level","currentValue":"high","options":[{"value":"low"},{"value":"high"}]}]}`
	c, b, _, _ := newPipeBinding(t, initCfg, true)

	// Queue a config_option_update confirming (a, low); StartRequest must drain it before applySettings.
	if err := c.handleFrame(sessionUpdateFrame(`{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","currentValue":"a","options":[{"value":"a"},{"value":"b"}]},{"id":"thought_level","currentValue":"low","options":[{"value":"low"},{"value":"high"}]}]}`)); err != nil {
		t.Fatal(err)
	}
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
	countFile, envFile, bin := filepath.Join(base, "invocations"), filepath.Join(base, "env"), filepath.Join(base, "fake-models")
	script := "#!/usr/bin/env python3\nimport os, sys, time\nopen(os.environ['COUNT_FILE'], 'a').write('1\\n')\nopen(os.environ['ENV_FILE'], 'w').write(os.environ.get('AGY_CLI_DISABLE_AUTO_UPDATE', ''))\ntime.sleep(0.08)\nsys.stdout.write('gemini-4-neon-low   Gemini 4 Neon (Low)\\ngemini-4-neon-high  Gemini 4 Neon (High)\\ngemini-4-flash      Gemini 4 Flash\\n')\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COUNT_FILE", countFile)
	t.Setenv("ENV_FILE", envFile)
	d, err := New(Config{Bin: bin, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	// Concurrent cold callers (including one short-timeout caller that gives up
	// early) share a single flight without killing the subprocess for surviving
	// callers, and coalesce into exactly 1 invocation.
	var wg sync.WaitGroup
	var okCount atomic.Int32
	results := make([][]driver.RouteModel, 4)
	for i := range 4 {
		wg.Go(func() {
			rows, err := d.Models(t.Context(), "")
			if err != nil {
				t.Errorf("caller %d failed: %v", i, err)
				return
			}
			results[i] = rows
			okCount.Add(1)
		})
	}
	// Wait until the shared flight is active before attaching the short-timeout caller.
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		d.modelsMu.Lock()
		active := d.modelsFlight != nil
		d.modelsMu.Unlock()
		if active || time.Now().After(deadline) {
			break
		}
	}
	shortCtx, cancelShort := context.WithTimeout(t.Context(), 15*time.Millisecond)
	defer cancelShort()
	if _, err := d.Models(shortCtx, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("short caller got %v want DeadlineExceeded", err)
	}
	wg.Wait()
	if okCount.Load() != 4 {
		t.Fatalf("expected 4 succeeding callers, got %d", okCount.Load())
	}
	rawCount, err := os.ReadFile(countFile)
	if err != nil || strings.Count(string(rawCount), "1\n") != 1 {
		t.Fatalf("expected 1 coalesced invocation, got %q (err=%v)", rawCount, err)
	}
	if gotEnv, err := os.ReadFile(envFile); err != nil || string(gotEnv) != "true" {
		t.Fatalf("AGY_CLI_DISABLE_AUTO_UPDATE = %q (err=%v), want true", gotEnv, err)
	}

	// Mutating returned Thinking slice must not corrupt cached copy or sibling results.
	results[0][0].Thinking[0] = "MUTATED"
	if results[1][0].Thinking[0] != "low" {
		t.Fatalf("aliased Thinking slice across concurrent callers: %+v", results[1][0].Thinking)
	}
	if cached, err := d.Models(t.Context(), ""); err != nil || !slices.Equal(cached[0].Thinking, []string{"low", "high"}) {
		t.Fatalf("cache was corrupted by caller mutation: %+v err=%v", cached, err)
	}
}

func TestModelsSWRSettingsLiveUpdateOverflowAndClose(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	genFile, gateFile, bin := filepath.Join(base, "gen"), filepath.Join(base, "gate"), filepath.Join(base, "fake-models-swr")
	if err := os.WriteFile(genFile, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env python3
import os, sys, time
while os.path.exists(os.environ['GATE_FILE']):
    time.sleep(0.01)
gen = open(os.environ['GEN_FILE']).read().strip()
if gen == 'overflow':
    sys.stdout.write('a' * (5 * 1024 * 1024))
    sys.stdout.flush()
    sys.exit(0)
sys.stdout.write(f"gemini-{gen}\tGemini {gen}\ngemini-alt\tGemini Alt\n")
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEN_FILE", genFile)
	t.Setenv("GATE_FILE", gateFile)

	d, err := New(Config{Bin: bin, Root: root})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Initial cold load populates cache.
	rows, err := d.Models(t.Context(), "")
	if err != nil || len(rows) != 2 || rows[0].ID != "gemini-v1" || rows[0].Default || rows[1].Default {
		t.Fatalf("cold models = %+v err=%v", rows, err)
	}

	// 2. Editing settings.json updates Default immediately on cache hit without respawning agy models.
	settingsPath := filepath.Join(root, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"model":"gemini-alt"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(genFile, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, err = d.Models(t.Context(), "")
	if err != nil || rows[0].ID != "gemini-v1" || !rows[1].Default {
		t.Fatalf("settings.json edit not reflected on cache hit: %+v err=%v", rows, err)
	}
	if err := os.Remove(settingsPath); err != nil {
		t.Fatal(err)
	}
	rows, err = d.Models(t.Context(), "")
	if err != nil || rows[0].Default || rows[1].Default {
		t.Fatalf("settings.json removal not reflected on cache hit: %+v err=%v", rows, err)
	}

	// 3. Stale-While-Revalidate returns cached rows immediately even while background refresh is blocked.
	if err := os.WriteFile(gateFile, []byte("hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.modelsMu.Lock()
	d.cachedModelsAt = time.Now().Add(-(modelsFreshTTL + time.Minute))
	d.modelsMu.Unlock()

	start := time.Now()
	swrRows, err := d.Models(t.Context(), "")
	if err != nil || len(swrRows) != 2 || swrRows[0].ID != "gemini-v1" {
		t.Fatalf("SWR hit = %+v err=%v", swrRows, err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("SWR blocked caller for %v", elapsed)
	}
	// Release gate and wait for background refresh to publish v2.
	if err := os.Remove(gateFile); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		got, err := d.Models(t.Context(), "")
		if err == nil && len(got) == 2 && got[0].ID == "gemini-v2" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background SWR refresh did not update cache: %+v err=%v", got, err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 4. Close cancels an active background SWR refresh cleanly without leaking.
	if err := os.WriteFile(gateFile, []byte("hold"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.modelsMu.Lock()
	d.cachedModelsAt = time.Now().Add(-(modelsFreshTTL + time.Minute))
	d.modelsMu.Unlock()
	if _, err := d.Models(t.Context(), ""); err != nil {
		t.Fatalf("SWR trigger before Close failed: %v", err)
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- d.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Driver.Close hung waiting for blocked SWR refresh")
	}

	// 5. Oversized stdout (>4 MiB) is cancelled and rejected with ErrUnavailable.
	if err := os.Remove(gateFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(genFile, []byte("overflow"), 0o600); err != nil {
		t.Fatal(err)
	}
	d2, err := New(Config{Bin: bin, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if _, err := d2.Models(t.Context(), ""); !errors.Is(err, driver.ErrUnavailable) {
		t.Fatalf("overflow expected ErrUnavailable, got %v", err)
	}
}
