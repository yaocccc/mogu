//go:build unix

package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/require"
)

func newTestAdapter(t *testing.T) (*Adapter, *testPeer) {
	t.Helper()
	peer := newSandboxPeer(t)
	a, err := NewAdapter(AdapterConfig{
		Bin:  peer.cfg.Bin,
		Home: peer.cfg.Home,
		Args: peer.cfg.Args,
		Env:  peer.cfg.Env,
	})
	require.NoError(t, err)
	return a, peer
}

func TestColdGatesNeverStartWriterOrMutateStorage(t *testing.T) {
	a, peer := newTestAdapter(t)
	key := driver.NativeKey{Kind: Kind, Namespace: a.DiscoveryNamespace(), ID: "cold-session-1"}

	_, err := a.ReadHistory(t.Context(), key, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrUnavailable), "Gate A ReadHistory must fail closed", err)

	_, err = a.Models(t.Context(), peer.cfg.Dir)
	require.That(t, errors.Is(err, driver.ErrUnavailable), "Gate B Models must fail closed", err)

	_, err = a.RouteModels(t.Context(), peer.cfg.Dir)
	require.That(t, errors.Is(err, driver.ErrUnavailable), "Gate B RouteModels must fail closed", err)

	_, err = a.Discover(t.Context(), "")
	require.That(t, errors.Is(err, driver.ErrUnavailable), "Discover must fail closed", err)

	// Verify zero subprocess invocations and zero startup side effects in HOME.
	require.That(t, len(peer.journalEntries(t)) == 0, "cold calls spawned ACP subprocess")
	_, statErr := os.Stat(filepath.Join(peer.cfg.Home, ".gemini", "antigravity-cli", "settings.json"))
	require.That(t, errors.Is(statErr, os.ErrNotExist), "cold calls created native settings side effect")
}

func TestAbsenceOfMCPCredentialInjectionAndExclusiveOwnership(t *testing.T) {
	a, peer := newTestAdapter(t)

	var mcpIssued atomic.Int32
	issueMCP := func(askquestion.Host) (string, string, func(), error) {
		mcpIssued.Add(1)
		return "http://127.0.0.1:9999/mcp", "secret-bearer-token-must-never-appear", func() {}, nil
	}

	w, err := a.Open(t.Context(), driver.OpenRequest{
		CWD:      peer.cfg.Dir,
		Epoch:    1,
		IssueMCP: issueMCP,
	})
	require.NoError(t, err)
	defer w.Close()

	require.That(t, mcpIssued.Load() == 0, "Gate M violated: IssueMCP was called")
	key := w.Source().Key
	require.That(t, key.Kind == Kind && key.Namespace == a.DiscoveryNamespace() && key.ID != "", key)

	// Second writer for the same NativeKey must fail with driver.ErrBusy.
	_, dupErr := a.Open(t.Context(), driver.OpenRequest{
		CWD:    peer.cfg.Dir,
		Resume: &key,
		Epoch:  2,
	})
	require.That(t, errors.Is(dupErr, driver.ErrBusy), "duplicate writer allowed", dupErr)

	// Close first writer, then resume exact NativeKey with IssueMCP provided again.
	require.NoError(t, w.Close())
	require.NoError(t, w.Close()) // Idempotent Close.

	w2, err := a.Open(t.Context(), driver.OpenRequest{
		CWD:      peer.cfg.Dir,
		Resume:   &key,
		Epoch:    3,
		IssueMCP: issueMCP,
	})
	require.NoError(t, err)
	defer w2.Close()
	require.That(t, mcpIssued.Load() == 0 && w2.Source().Key == key && w2.Source().Epoch == 3, w2.Source())

	// Inspect independent fixture journal & saved conversation storage: mcpCount == 0, zero auth headers.
	for _, entry := range peer.journalEntries(t) {
		if entry["method"] == "session/new:mcp" || entry["method"] == "session/resume:mcp" {
			require.That(t, entry["mcpCount"] == float64(0) && entry["hasAuthHeader"] == false, entry)
		}
	}
	convBytes, err := os.ReadFile(filepath.Join(peer.cfg.Home, ".gemini", "antigravity-cli", "conversations", key.ID+".json"))
	require.NoError(t, err)
	require.That(t, !strings.Contains(string(convBytes), "secret-bearer-token"), "token leaked to native storage")
}

func TestPostCreateSettingsFailurePreservesCreationFence(t *testing.T) {
	a, peer := newTestAdapter(t)

	// Requesting an unknown InitialModel fails AFTER session/new has already created
	// the session on disk. Open must NOT return ErrCreateNotWritten.
	w, err := a.Open(t.Context(), driver.OpenRequest{
		CWD:          peer.cfg.Dir,
		Epoch:        1,
		InitialModel: driver.Model{Provider: DefaultProvider, ID: "nonexistent-model"},
	})
	require.That(t, w == nil && errors.Is(err, driver.ErrSettingsUnconfirmed) && !errors.Is(err, driver.ErrCreateNotWritten), "misreported post-create failure as ErrCreateNotWritten", err)
	require.That(t, peer.countMethod(t, "session/new") == 1, "expected exactly 1 session/new")

	// Pre-write validation failure (relative CWD) occurs BEFORE session/new and
	// legitimately reports ErrCreateNotWritten.
	w, err = a.Open(t.Context(), driver.OpenRequest{
		CWD:   "relative/path",
		Epoch: 2,
	})
	require.That(t, w == nil && errors.Is(err, driver.ErrCreateNotWritten), err)
	require.That(t, peer.countMethod(t, "session/new") == 1, "invalid CWD invoked session/new")
}

func TestModelSwitchThinkingResetSilentFallbackAndConfirmSettings(t *testing.T) {
	a, peer := newTestAdapter(t)
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	// 1. Default model gemini-4-neon accepts xhigh and calls ConfirmSettings before prompt.
	var confirmedThinking string
	confirmedCount := 0
	out, err := w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-1",
		Provider:    DefaultProvider,
		Model:       "gemini-4-neon",
		Thinking:    "xhigh",
		Intent:      "next",
		Text:        "first prompt",
		ConfirmSettings: func(_ context.Context, actual string) error {
			confirmedCount++
			confirmedThinking = actual
			// At the exact moment ConfirmSettings runs, session/prompt must NOT have been sent yet!
			require.That(t, peer.countMethod(t, "session/prompt") == 0, "prompt written before ConfirmSettings")
			return nil
		},
	}, nil)
	require.That(t, err == nil && out.State == driver.Accepted && out.Outcome == driver.TurnCompleted, out, err)
	require.That(t, confirmedCount == 1 && confirmedThinking == "xhigh" && peer.countMethod(t, "session/prompt") == 1, confirmedCount, confirmedThinking)

	// 2. Switching to gemini-3.1-pro narrows thought_level to [low, high].
	// Requesting xhigh must be rejected BEFORE ConfirmSettings and BEFORE session/prompt!
	confirmCalledOnInvalid := false
	out, err = w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-2",
		Provider:    DefaultProvider,
		Model:       "gemini-3.1-pro",
		Thinking:    "xhigh",
		Intent:      "next",
		Text:        "must not send",
		ConfirmSettings: func(context.Context, string) error {
			confirmCalledOnInvalid = true
			return nil
		},
	}, nil)
	require.That(t, out.State == driver.NotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed) && !confirmCalledOnInvalid, out, err)
	require.That(t, peer.countMethod(t, "session/prompt") == 1, "sent prompt with unconfirmed thinking")

	// 3. Switching to gemini-pro-orchestrator removes thought_level completely;
	// non-empty thinking is rejected, empty thinking succeeds.
	out, err = w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-3-bad",
		Provider:    DefaultProvider,
		Model:       "gemini-pro-orchestrator",
		Thinking:    "high",
		Intent:      "next",
		Text:        "must not send",
	}, nil)
	require.That(t, out.State == driver.NotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed), out, err)
	require.That(t, peer.countMethod(t, "session/prompt") == 1, "sent prompt with unsupported orchestrator thinking")

	out, err = w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-3-ok",
		Provider:    DefaultProvider,
		Model:       "gemini-pro-orchestrator",
		Thinking:    "",
		Intent:      "next",
		Text:        "orchestrator prompt",
	}, nil)
	require.That(t, err == nil && out.State == driver.Accepted && peer.countMethod(t, "session/prompt") == 2, out, err)

	// 4. ConfirmSettings failure aborts prompt delivery as NotWritten.
	sentinel := errors.New("version conflict")
	out, err = w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-4",
		Provider:    DefaultProvider,
		Model:       "gemini-3.1-pro",
		Thinking:    "low",
		Intent:      "next",
		Text:        "aborted by confirm",
		ConfirmSettings: func(context.Context, string) error {
			return sentinel
		},
	}, nil)
	require.That(t, out.State == driver.NotWritten && errors.Is(err, sentinel) && peer.countMethod(t, "session/prompt") == 2, out, err)

	// 5. Silent native thinking fallback is caught and rejected before prompt write.
	peer.writeConfig(t, `{"silentThinkingFallback":"high"}`)
	out, err = w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-5",
		Provider:    DefaultProvider,
		Model:       "gemini-3.1-pro",
		Thinking:    "low",
		Intent:      "next",
		Text:        "silent fallback must fail",
	}, nil)
	require.That(t, out.State == driver.NotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed) && peer.countMethod(t, "session/prompt") == 2, out, err)

	// 6. Slash commands, Steer/FollowUp, Speed, and Images are rejected on the server before writing.
	peer.writeConfig(t, `{}`)
	for _, rejectedIn := range []driver.Input{
		{OperationID: "op-cmd", Text: "/compact", Intent: "next"},
		{OperationID: "op-steer", Text: "hello", Intent: "steer"},
		{OperationID: "op-follow", Text: "hello", Intent: "followUp"},
		{OperationID: "op-speed", Text: "hello", Intent: "next", Speed: "fast"},
		{OperationID: "op-img", Text: "hello", Intent: "next", Images: []driver.Image{{MIMEType: "image/png", Data: "AAAA"}}},
	} {
		out, err = w.SubmitPrompt(t.Context(), rejectedIn, nil)
		require.That(t, out.State == driver.NotWritten && err != nil, rejectedIn.OperationID, out, err)
	}
	require.That(t, peer.countMethod(t, "session/prompt") == 2, "unsupported input reached session/prompt")
}

func TestWriteBarrierCancellationCrashUnknownAndIdleFences(t *testing.T) {
	a, peer := newTestAdapter(t)
	peer.writeConfig(t, `{"holdPrompt":true}`)
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	// ConfirmIdle and BackgroundIdle fail closed (false) so unproven background
	// activity prevents unsafe writer reclamation.
	idle, err := w.ConfirmIdle(t.Context())
	require.That(t, err == nil && !idle, idle, err)
	bgIdle, err := w.BackgroundIdle(t.Context())
	require.That(t, err == nil && !bgIdle, bgIdle, err)

	// 1. Cancellation BEFORE write barrier (pre-cancelled context) writes zero prompts.
	preCtx, preCancel := context.WithCancel(t.Context())
	preCancel()
	preBarrier := make(chan struct{})
	out, err := w.SubmitPrompt(preCtx, driver.Input{OperationID: "op-pre", Text: "never written", Intent: "next"}, preBarrier)
	<-preBarrier
	require.That(t, out.State == driver.NotWritten && peer.countMethod(t, "session/prompt") == 0, out, err)

	// 2. Cancellation AFTER write barrier via Stop() sends session/cancel and
	// settles the in-flight request with TurnInterrupted ("cancelled").
	written := make(chan struct{})
	resCh := make(chan struct {
		out PromptOutcome
		err error
	}, 1)
	go func() {
		o, e := w.SubmitPrompt(t.Context(), driver.Input{OperationID: "op-held", Text: "long task", Intent: "next"}, written)
		resCh <- struct {
			out PromptOutcome
			err error
		}{o, e}
	}()
	<-written
	// Wait deterministically for the fixture to enter held state before calling Stop.
	_, err = w.client.Call(t.Context(), "fixture/waitHeldPrompt", map[string]string{"sessionId": w.Source().Key.ID}, nil)
	require.NoError(t, err)

	// Concurrent second prompt on the same writer must be rejected immediately as NotWritten / ErrBusy.
	dupOut, dupErr := w.SubmitPrompt(t.Context(), driver.Input{OperationID: "op-concurrent", Text: "second", Intent: "next"}, nil)
	require.That(t, dupOut.State == driver.NotWritten && errors.Is(dupErr, driver.ErrBusy), dupOut, dupErr)

	require.NoError(t, w.Stop(t.Context()))
	res := <-resCh
	require.That(t, res.err == nil && res.out.State == driver.Accepted && res.out.Outcome == driver.TurnInterrupted && res.out.StopReason == "cancelled", res)
	require.That(t, peer.countMethod(t, "session/prompt") == 1 && peer.countMethod(t, "session/cancel") == 1, "unexpected prompt/cancel counts")

	// 3. Process crash after prompt persistence reports Unknown + ErrDeliveryUnknown with zero resend.
	peer.writeConfig(t, `{"crashAfterPromptPersist":true}`)
	crashOut, crashErr := w.SubmitPrompt(t.Context(), driver.Input{OperationID: "op-crash", Text: "crash me", Intent: "next"}, nil)
	require.That(t, crashOut.State == driver.Unknown && errors.Is(crashErr, driver.ErrDeliveryUnknown), crashOut, crashErr)
	require.That(t, peer.countMethod(t, "session/prompt") == 2, "automatic resend occurred after crash")

	// 4. Lost acknowledgment (caller timeout after prompt write) reports Unknown + ErrDeliveryUnknown with zero resend.
	a2, peer2 := newTestAdapter(t)
	peer2.writeConfig(t, `{"lostPromptReply":true}`)
	w2, err := a2.Open(t.Context(), driver.OpenRequest{CWD: peer2.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w2.Close()
	shortCtx, shortCancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer shortCancel()
	lostOut, lostErr := w2.SubmitPrompt(shortCtx, driver.Input{OperationID: "op-lost", Text: "lost reply", Intent: "next"}, nil)
	require.That(t, lostOut.State == driver.Unknown && errors.Is(lostErr, driver.ErrDeliveryUnknown), lostOut, lostErr)
	require.That(t, peer2.countMethod(t, "session/prompt") == 1, "automatic resend occurred after lost reply")
}

func TestGroupedOptionsAndOutOfOrderConfigPushRaces(t *testing.T) {
	a, peer := newTestAdapter(t)
	// Grouped model options + unadvertised boolean option + earlier conflicting push
	// BEFORE the set_config_option reply: causal fence processes the earlier push
	// first so the authoritative reply ("low") wins cleanly.
	peer.writeConfig(t, `{"groupedModels":true,"injectUnadvertisedBoolean":true,"pushConflictingConfigUpdate":"high","conflictBeforeReply":true}`)
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	routes, err := w.LiveModels(t.Context(), nil)
	require.That(t, err == nil && len(routes) == 3 && routes[0].ID == "gemini-4-neon", routes, err)

	out, err := w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-causal-ok",
		Provider:    DefaultProvider,
		Model:       "gemini-4-neon",
		Thinking:    "low",
		Intent:      "next",
		Text:        "causal before reply",
	}, nil)
	require.That(t, err == nil && out.State == driver.Accepted && peer.countMethod(t, "session/prompt") == 1, out, err)

	// Now test an unsolicited server config_option_update arriving AFTER set_config_option
	// that overrides "low" back to "high" before the next prompt: final check must
	// detect the drift when drained and reject if unconfirmed!
	peer.writeConfig(t, `{"pushConflictingConfigUpdate":"high","conflictBeforeReply":false}`)
	// Trigger a set_config_option("medium") where the server immediately pushes "high" right after replying:
	// wait briefly if needed or run two back-to-back checks so the post-reply push is framed.
	out2, err2 := w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-post-push",
		Provider:    DefaultProvider,
		Model:       "gemini-4-neon",
		Thinking:    "medium",
		Intent:      "next",
		Text:        "check post push",
	}, nil)
	if err2 == nil {
		// If the post-reply notification arrived slightly after drainCurrent(), it
		// must still update ConfigController so the subsequent observation sees "high".
		deadline := time.Now().Add(time.Second)
		for w.cfg.Snapshot().CurrentThinking != "high" && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		require.That(t, w.cfg.Snapshot().CurrentThinking == "high", "post-reply config_option_update was lost", out2)
	} else {
		require.That(t, out2.State == driver.NotWritten && errors.Is(err2, driver.ErrSettingsUnconfirmed), out2, err2)
	}
}

type bgTestDriver struct {
	fgIdle bool
	bgIdle bool
	ch     chan driver.Event
}

func (d *bgTestDriver) ReadHistory(context.Context, driver.NativeKey, driver.Span) (driver.History, error) {
	return driver.History{}, driver.ErrUnavailable
}
func (d *bgTestDriver) Models(context.Context, string) ([]driver.Model, error) { return nil, nil }
func (d *bgTestDriver) Discover(context.Context, string) (driver.Page, error) {
	return driver.Page{}, nil
}
func (d *bgTestDriver) Open(_ context.Context, req driver.OpenRequest) (driver.Binding, error) {
	return &bgTestBinding{
		src:    driver.Source{Key: driver.NativeKey{Kind: Kind, Namespace: "/ns", ID: "s1"}, Epoch: req.Epoch},
		fgIdle: d.fgIdle,
		bgIdle: d.bgIdle,
		ch:     d.ch,
	}, nil
}

type bgTestBinding struct {
	src    driver.Source
	fgIdle bool
	bgIdle bool
	ch     chan driver.Event
}

func (b *bgTestBinding) Source() driver.Source       { return b.src }
func (b *bgTestBinding) Events() <-chan driver.Event { return b.ch }
func (b *bgTestBinding) Send(context.Context, driver.Input) (driver.Receipt, error) {
	return driver.Receipt{}, nil
}
func (b *bgTestBinding) Stop(context.Context) error                   { return nil }
func (b *bgTestBinding) Close() error                                 { return nil }
func (b *bgTestBinding) ConfirmIdle(context.Context) (bool, error)    { return b.fgIdle, nil }
func (b *bgTestBinding) BackgroundIdle(context.Context) (bool, error) { return b.bgIdle, nil }

func TestExecutionControllerBackgroundIdleAndStaleEpochIsolation(t *testing.T) {
	ch1 := make(chan driver.Event, 8)
	d := &bgTestDriver{fgIdle: true, bgIdle: false, ch: ch1}
	reg, err := driver.NewRegistry(driver.Instance{ID: "agy-test", Kind: Kind, Driver: d, Health: driver.Ready})
	require.NoError(t, err)

	var ctrl execution.Controller
	s1, err := ctrl.Open(t.Context(), reg, "agy-test", driver.OpenRequest{CWD: "/tmp", Epoch: 1})
	require.NoError(t, err)

	// Foreground idle is true, but BackgroundIdle is false -> ConfirmRelease MUST return false!
	fg, err := s1.ConfirmIdle(t.Context())
	require.That(t, err == nil && fg, fg, err)
	rel, err := s1.ConfirmRelease(t.Context())
	require.That(t, err == nil && !rel, "BackgroundIdle=false failed to block ConfirmRelease", rel, err)

	close(ch1)
	require.NoError(t, s1.Close())

	// Epoch 2 must drop stale events stamped with Epoch 1 or non-monotonic Seq.
	ch2 := make(chan driver.Event, 8)
	d.ch = ch2
	d.bgIdle = true
	s2, err := ctrl.Open(t.Context(), reg, "agy-test", driver.OpenRequest{CWD: "/tmp", Epoch: 2})
	require.NoError(t, err)
	defer s2.Close()

	key := s2.Source().Key
	ch2 <- driver.Event{Source: driver.Source{Key: key, Epoch: 1}, Seq: 1, Kind: driver.NameUpdated, Text: "stale-epoch"}
	ch2 <- driver.Event{Source: driver.Source{Key: key, Epoch: 2}, Seq: 5, Kind: driver.NameUpdated, Text: "valid-epoch-2"}
	ch2 <- driver.Event{Source: driver.Source{Key: key, Epoch: 2}, Seq: 4, Kind: driver.NameUpdated, Text: "non-monotonic-seq"}
	ch2 <- driver.Event{Source: driver.Source{Key: key, Epoch: 2}, Seq: 6, Kind: driver.NameUpdated, Text: "after-non-monotonic"}

	evA := <-s2.Events()
	evB := <-s2.Events()
	require.That(t, evA.Text == "valid-epoch-2" && evB.Text == "after-non-monotonic", "stale or out-of-order event leaked", evA, evB)
	rel2, err := s2.ConfirmRelease(t.Context())
	require.That(t, err == nil && rel2, rel2, err)
}

func TestThreeFakeBackendsOperateIndependently(t *testing.T) {
	a, peer := newTestAdapter(t)
	_, file, _, _ := runtime.Caller(0)
	repoTests := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "tests"))
	fakePi := filepath.Join(repoTests, "fake_rpc.py")
	fakeCodex := filepath.Join(repoTests, "fake_codex_app_server.py")

	// 1. Run Agy session writer in the shared sandbox root.
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	out, err := w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-agy-iso",
		Text:        "hello agy",
		Intent:      "next",
	}, nil)
	require.That(t, err == nil && out.State == driver.Accepted, out, err)
	require.NoError(t, w.Close())

	// 2. Run fake Codex App Server in the same sandbox root ($CODEX_HOME).
	codexCmd := exec.CommandContext(t.Context(), fakeCodex, "app-server")
	codexCmd.Dir = peer.cfg.Dir
	codexCmd.Env = peer.cfg.Env
	codexCmd.Stdin = strings.NewReader(`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"mogu","version":"1"}}}` + "\n")
	codexOut, err := codexCmd.Output()
	require.NoError(t, err)
	var codexReply map[string]any
	require.NoError(t, json.Unmarshal(codexOut, &codexReply))
	require.That(t, codexReply["result"] != nil, string(codexOut))

	// 3. Run fake Pi RPC in the same sandbox root ($PI_CODING_AGENT_DIR).
	piCmd := exec.CommandContext(t.Context(), fakePi, "--mode", "rpc")
	piCmd.Dir = peer.cfg.Dir
	piCmd.Env = append(append([]string(nil), peer.cfg.Env...), "MOGU_TEST_DIR="+filepath.Join(peer.root, "pi"))
	piCmd.Stdin = strings.NewReader(`{"id":"1","type":"get_state"}` + "\n")
	piOut, err := piCmd.Output()
	require.NoError(t, err)
	var piReply struct {
		Type    string `json:"type"`
		Success bool   `json:"success"`
	}
	require.NoError(t, json.Unmarshal(piOut, &piReply))
	require.That(t, piReply.Type == "response" && piReply.Success, string(piOut))

	// Verify storage isolation: Agy wrote only to $HOME/.gemini/antigravity-cli,
	// never creating files inside $PI_CODING_AGENT_DIR or $CODEX_HOME/agy*.
	piEntries, err := os.ReadDir(filepath.Join(peer.root, "pi"))
	require.NoError(t, err)
	for _, e := range piEntries {
		require.That(t, !strings.Contains(e.Name(), "antigravity") && !strings.Contains(e.Name(), "agy"), "Agy polluted Pi directory", e.Name())
	}
	codexEntries, err := os.ReadDir(filepath.Join(peer.root, "codex"))
	require.NoError(t, err)
	for _, e := range codexEntries {
		require.That(t, !strings.Contains(e.Name(), "antigravity") && !strings.Contains(e.Name(), "agy"), "Agy polluted Codex directory", e.Name())
	}
}
