//go:build unix

package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

	// 1. Pre-write validation failures (relative CWD, missing CWD, CreatePath) occur BEFORE
	// session/new and legitimately report ErrCreateNotWritten with zero session/new calls.
	for _, badReq := range []driver.OpenRequest{
		{CWD: "relative/path", Epoch: 1},
		{CWD: filepath.Join(peer.root, "does-not-exist"), Epoch: 2},
		{CWD: peer.cfg.Dir, CreatePath: "custom.db", Epoch: 3},
	} {
		w, err := a.Open(t.Context(), badReq)
		require.That(t, w == nil && errors.Is(err, driver.ErrCreateNotWritten) && !errors.Is(err, driver.ErrDeliveryUnknown), badReq, err)
	}
	require.That(t, peer.countMethod(t, "session/new") == 0, "pre-write failure invoked session/new")

	// 2. Native -32000 (requireAuth) and -32602 rejection AFTER writing session/new:
	// creation WAS attempted (count == 1), so Open must NOT return ErrCreateNotWritten!
	peer.writeConfig(t, `{"requireAuth":true}`)
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 4})
	require.That(t, w == nil && err != nil && !errors.Is(err, driver.ErrCreateNotWritten) && !errors.Is(err, driver.ErrDeliveryUnknown), "requireAuth after session/new misclassified", err)
	require.That(t, peer.countMethod(t, "session/new") == 1, peer.countMethod(t, "session/new"))

	// 3. Lost reply / caller deadline after session/new write reports ErrDeliveryUnknown (never ErrCreateNotWritten).
	pLost := newSandboxPeer(t)
	hangNew := filepath.Join(pLost.root, "hang_new.py")
	require.NoError(t, os.WriteFile(hangNew, []byte(`#!/usr/bin/env python3
import json, signal, sys
for line in sys.stdin:
    msg = json.loads(line)
    if msg.get("method") == "initialize":
        sys.stdout.write(json.dumps({"jsonrpc":"2.0","id":msg["id"],"result":{"protocolVersion":1,"agentCapabilities":{},"agentInfo":{"name":"hang","version":"1.6.2"}}}) + "\n")
        sys.stdout.flush()
    elif msg.get("method") == "session/new":
        signal.pause()
`), 0755))
	aLost, err := NewAdapter(AdapterConfig{Bin: hangNew, Home: pLost.cfg.Home, Args: pLost.cfg.Args, Env: pLost.cfg.Env})
	require.NoError(t, err)
	shortCtx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	wLost, lostErr := aLost.Open(shortCtx, driver.OpenRequest{CWD: pLost.cfg.Dir, Epoch: 1})
	require.That(t, wLost == nil && errors.Is(lostErr, driver.ErrDeliveryUnknown) && !errors.Is(lostErr, driver.ErrCreateNotWritten), lostErr)

	// 4. Requesting an unknown InitialModel fails AFTER session/new has already created
	// the session on disk. Open must NOT return ErrCreateNotWritten.
	peer.writeConfig(t, `{}`)
	w, err = a.Open(t.Context(), driver.OpenRequest{
		CWD:          peer.cfg.Dir,
		Epoch:        5,
		InitialModel: driver.Model{Provider: DefaultProvider, ID: "nonexistent-model"},
	})
	require.That(t, w == nil && errors.Is(err, driver.ErrSettingsUnconfirmed) && !errors.Is(err, driver.ErrCreateNotWritten), "misreported post-create failure as ErrCreateNotWritten", err)
	require.That(t, peer.countMethod(t, "session/new") == 2, "expected 2 total session/new attempts")
}

func TestStorageScopedExclusiveOwnershipAliasesAndResumeIdentity(t *testing.T) {
	a1, peer := newTestAdapter(t)
	w1, err := a1.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	k := w1.Source().Key

	// 1. Different Adapter instance sharing the same HOME must fail BEFORE spawning/resuming.
	a2, err := NewAdapter(AdapterConfig{Bin: peer.cfg.Bin, Home: peer.cfg.Home, Args: peer.cfg.Args, Env: peer.cfg.Env})
	require.NoError(t, err)
	w2, err := a2.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &k, Epoch: 2})
	require.That(t, w2 == nil && errors.Is(err, driver.ErrBusy) && peer.countMethod(t, "session/resume") == 0, w2, err, peer.countMethod(t, "session/resume"))

	// 2. Symlink alias pointing to the same HOME (or only leaf `conversations` dir)
	// resolves to the same physical conversation storage scope with zero resume.
	aliasHome := filepath.Join(peer.root, "home-symlink")
	require.NoError(t, os.Symlink(peer.cfg.Home, aliasHome))
	aAlias, err := NewAdapter(AdapterConfig{Bin: peer.cfg.Bin, Home: aliasHome, Args: peer.cfg.Args, Env: peer.cfg.Env})
	require.NoError(t, err)
	require.That(t, aAlias.DiscoveryNamespace() == a1.DiscoveryNamespace(), aAlias.DiscoveryNamespace(), a1.DiscoveryNamespace())
	wAlias, err := aAlias.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &k, Epoch: 3})
	require.That(t, wAlias == nil && errors.Is(err, driver.ErrBusy) && peer.countMethod(t, "session/resume") == 0, wAlias, err)

	convAliasHome := filepath.Join(peer.root, "home-conv-alias")
	convAliasCLI := filepath.Join(convAliasHome, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(convAliasCLI, 0700))
	require.NoError(t, os.Symlink(
		filepath.Join(peer.cfg.Home, ".gemini", "antigravity-cli", "conversations"),
		filepath.Join(convAliasCLI, "conversations"),
	))
	aConvAlias, err := NewAdapter(AdapterConfig{Bin: peer.cfg.Bin, Home: convAliasHome, Args: peer.cfg.Args, Env: peer.cfg.Env})
	require.NoError(t, err)
	require.That(t, aConvAlias.DiscoveryNamespace() == a1.DiscoveryNamespace(), aConvAlias.DiscoveryNamespace(), a1.DiscoveryNamespace())
	kConvAlias := k
	kConvAlias.Namespace = aConvAlias.DiscoveryNamespace()
	wConvAlias, err := aConvAlias.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &kConvAlias, Epoch: 4})
	peerConvAlias := *peer
	peerConvAlias.cfg.Home = convAliasHome
	require.That(t, wConvAlias == nil && errors.Is(err, driver.ErrBusy) && peerConvAlias.countMethod(t, "session/resume") == 0, wConvAlias, err)

	// Post-construction symlink swap that redirects physical conversations storage
	// away from the cached DiscoveryNamespace must be rejected before spawning.
	driftHome := filepath.Join(peer.root, "home-drift")
	driftCLI := filepath.Join(driftHome, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(filepath.Join(driftCLI, "conversations"), 0700))
	aDrift, err := NewAdapter(AdapterConfig{Bin: peer.cfg.Bin, Home: driftHome, Args: peer.cfg.Args, Env: peer.cfg.Env})
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(driftCLI, "conversations")))
	require.NoError(t, os.Symlink(
		filepath.Join(peer.cfg.Home, ".gemini", "antigravity-cli", "conversations"),
		filepath.Join(driftCLI, "conversations"),
	))
	driftCreateW, driftCreateErr := aDrift.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.That(t, driftCreateW == nil && errors.Is(driftCreateErr, driver.ErrHistory) && errors.Is(driftCreateErr, driver.ErrCreateNotWritten), driftCreateErr)

	// 3. Different storage (separate HOME) with the exact SAME session ID succeeds independently.
	otherPeer := newSandboxPeer(t)
	otherPeer.writeConfig(t, `{"fixedSessionId":"`+k.ID+`"}`)
	aOther, err := NewAdapter(AdapterConfig{Bin: otherPeer.cfg.Bin, Home: otherPeer.cfg.Home, Args: otherPeer.cfg.Args, Env: otherPeer.cfg.Env})
	require.NoError(t, err)
	wOther, err := aOther.Open(t.Context(), driver.OpenRequest{CWD: otherPeer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	require.That(t, wOther.Source().Key.ID == k.ID && wOther.Source().Key.Namespace != k.Namespace, wOther.Source().Key, k)
	require.NoError(t, wOther.Close())

	// 4. Close w1, then race two concurrent Open(Resume) calls on the same Adapter:
	// atomic pre-spawn reservation ensures total session/resume count == 1!
	require.NoError(t, w1.Close())
	var wg sync.WaitGroup
	var wins, busyCount atomic.Int32
	var winner *SessionWriter
	var winMu sync.Mutex
	startGate := make(chan struct{})
	for i := range 2 {
		wg.Add(1)
		go func(ep uint64) {
			defer wg.Done()
			<-startGate
			got, openErr := a1.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &k, Epoch: ep})
			if openErr == nil {
				wins.Add(1)
				winMu.Lock()
				winner = got
				winMu.Unlock()
			} else if errors.Is(openErr, driver.ErrBusy) {
				busyCount.Add(1)
			}
		}(uint64(10 + i))
	}
	close(startGate)
	wg.Wait()
	require.That(t, wins.Load() == 1 && busyCount.Load() == 1 && winner != nil && winner.Source().Key == k, wins.Load(), busyCount.Load())
	require.That(t, peer.countMethod(t, "session/resume") == 1, "concurrent conflict executed extra session/resume", peer.countMethod(t, "session/resume"))
	require.NoError(t, winner.Close())

	// 5. Unrepresentable keys (Discriminator, wrong Namespace, bad ID) fail with ErrHistory and zero resume.
	for _, badKey := range []driver.NativeKey{
		{Kind: Kind, Namespace: k.Namespace, ID: k.ID, Discriminator: "sub"},
		{Kind: Kind, Namespace: "/other/ns", ID: k.ID},
		{Kind: "other", Namespace: k.Namespace, ID: k.ID},
		{Kind: Kind, Namespace: k.Namespace, ID: "bad/id"},
	} {
		badW, badErr := a1.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &badKey, Epoch: 20})
		require.That(t, badW == nil && errors.Is(badErr, driver.ErrHistory), badKey, badErr)
	}
	require.That(t, peer.countMethod(t, "session/resume") == 1, "invalid key invoked session/resume")

	// 6. Mismatched or omitted sessionId on session/resume must not publish a writer.
	for _, cfgJSON := range []string{`{"resumeSessionIdOverride":"hijacked-id"}`, `{"omitResumeSessionId":true}`} {
		peer.writeConfig(t, cfgJSON)
		badW, badErr := a1.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &k, Epoch: 21})
		require.That(t, badW == nil && errors.Is(badErr, driver.ErrHistory) && errors.Is(badErr, ErrProtocol), cfgJSON, badErr)
	}

	// 7. -32002 / -32603 on session/resume must return ErrUnavailable, NOT confirmed ErrNotFound.
	for _, codeCfg := range []string{`{"missingResumeCode":-32002}`, `{"missingResumeCode":-32603}`} {
		peer.writeConfig(t, codeCfg)
		missing := driver.NativeKey{Kind: Kind, Namespace: a1.DiscoveryNamespace(), ID: "unverified-missing-id"}
		badW, badErr := a1.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &missing, Epoch: 22})
		require.That(t, badW == nil && errors.Is(badErr, driver.ErrUnavailable) && !errors.Is(badErr, driver.ErrNotFound), codeCfg, badErr)
	}

	// 8. Unconfirmed cleanup retains the storage fence against subsequent Open.
	slotKey := storageSessionKey{storageDir: canonicalConversationsDir(peer.cfg.Home), sessionID: k.ID}
	releaseOrFenceSession(slotKey, nil, true)
	t.Cleanup(func() {
		storageMu.Lock()
		delete(storageSlots, slotKey)
		storageMu.Unlock()
	})
	peer.writeConfig(t, `{}`)
	resumesBefore := peer.countMethod(t, "session/resume")
	fencedW, fencedErr := a1.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Resume: &k, Epoch: 30})
	require.That(t, fencedW == nil && errors.Is(fencedErr, driver.ErrBusy) && peer.countMethod(t, "session/resume") == resumesBefore, fencedErr)
}

func TestOpenHandlesReverseRequestsAndPreservesBootstrapEventOrder(t *testing.T) {
	a, peer := newTestAdapter(t)
	peer.writeConfig(t, `{
		"reverseRequestsOnOpen": [
			{"id": "open-fs-1", "method": "fs/read_text_file", "params": {"path": "/etc/passwd"}},
			{"id": "open-elic-1", "method": "elicitation/create", "params": {"message": "token?"}},
			{"id": "open-perm-1", "method": "session/request_permission", "params": {"toolCall": {"toolCallId": "tc0"}, "options": [{"optionId": "a", "name": "Allow", "kind": "allow_once"}]}}
		],
		"updatesBeforeOpenReply": [
			{"sessionUpdate": "session_info_update", "title": "Early Bootstrap Title"}
		]
	}`)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	w, err := a.Open(ctx, driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	// Verify exact rejection counts recorded before Open returned.
	var fsRej, elicRej, permCancel int
	for _, row := range peer.journalEntries(t) {
		if row["method"] != "open_reverse_response" {
			continue
		}
		switch row["reverseMethod"] {
		case "fs/read_text_file":
			if row["hasError"] == true && row["errorCode"] == float64(-32601) {
				fsRej++
			}
		case "elicitation/create":
			if row["hasError"] == true && row["errorCode"] == float64(-32602) {
				elicRej++
			}
		case "session/request_permission":
			resMap, _ := row["result"].(map[string]any)
			outMap, _ := resMap["outcome"].(map[string]any)
			if outMap["outcome"] == "cancelled" {
				permCancel++
			}
		}
	}
	require.That(t, fsRej == 1 && elicRej == 1 && permCancel == 1, fsRej, elicRej, permCancel, peer.journalEntries(t))

	// IdentityReady must arrive first (Seq 1), followed in order by the early NameUpdated (Seq 2).
	ev1 := <-w.Events()
	ev2 := <-w.Events()
	require.That(t, ev1.Kind == driver.IdentityReady && ev1.Seq == 1, ev1)
	require.That(t, ev2.Kind == driver.NameUpdated && ev2.Text == "Early Bootstrap Title" && ev2.Seq == 2, ev2)
	require.NoError(t, w.Close())

	// 2. Burst of 65 early updates (>64 channel buffer) + InitialThinking during Open
	// must stage without waiting for external w.Events() consumption, then flush in order.
	aBurst, pBurst := newTestAdapter(t)
	var updates []any
	for i := range 65 {
		updates = append(updates, map[string]string{
			"sessionUpdate": "session_info_update",
			"title":         fmt.Sprintf("early-%02d", i),
		})
	}
	burstCfg, err := json.Marshal(map[string]any{
		"updatesBeforeOpenReply": updates,
		"emitInitialUpdates":     false,
	})
	require.NoError(t, err)
	pBurst.writeConfig(t, string(burstCfg))
	burstCtx, burstCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer burstCancel()
	wBurst, err := aBurst.Open(burstCtx, driver.OpenRequest{
		CWD:             pBurst.cfg.Dir,
		Epoch:           1,
		InitialThinking: "low",
	})
	require.NoError(t, err)
	require.That(t, wBurst.cfg.Snapshot().CurrentThinking == "low" && pBurst.countMethod(t, "session/set_config_option") == 1, wBurst.cfg.Snapshot())

	firstEv := <-wBurst.Events()
	require.That(t, firstEv.Kind == driver.IdentityReady && firstEv.Seq == 1, firstEv)
	for i := range 65 {
		ev := <-wBurst.Events()
		wantTitle := fmt.Sprintf("early-%02d", i)
		require.That(t, ev.Kind == driver.NameUpdated && ev.Text == wantTitle && ev.Seq == uint64(i+2), i, ev)
	}
	_, err = wBurst.client.Call(t.Context(), "fixture/final", map[string]int{"events": 0}, nil)
	require.NoError(t, err)
	exitEv, ok := <-wBurst.Events()
	require.That(t, ok && exitEv.Kind == driver.BindingExited && exitEv.Seq == 67, ok, exitEv)
	_, stillOpen := <-wBurst.Events()
	require.That(t, !stillOpen, "events channel stayed open after BindingExited")
	require.NoError(t, wBurst.Close())

	// 3. Exceeding maxBootstrapEvents during Open fails closed with ErrLimit and cleans up.
	aOver, pOver := newTestAdapter(t)
	var overUpdates []any
	for range maxBootstrapEvents + 16 {
		overUpdates = append(overUpdates, map[string]string{"sessionUpdate": "session_info_update", "title": "flood"})
	}
	overCfg, err := json.Marshal(map[string]any{"updatesBeforeOpenReply": overUpdates})
	require.NoError(t, err)
	pOver.writeConfig(t, string(overCfg))
	wOver, overErr := aOver.Open(t.Context(), driver.OpenRequest{CWD: pOver.cfg.Dir, Epoch: 1})
	require.That(t, wOver == nil && errors.Is(overErr, ErrLimit) && errors.Is(overErr, driver.ErrUnavailable) && !errors.Is(overErr, driver.ErrCreateNotWritten) && pOver.countMethod(t, "session/new") == 1, wOver, overErr, pOver.countMethod(t, "session/new"))

	// 4. Invalid final bootstrap notification fails projection without advancing the
	// processed watermark, never publishes a writer, and cleans up with no duplicate creation.
	aBadLast, pBadLast := newTestAdapter(t)
	pBadLast.writeConfig(t, `{"updatesBeforeOpenReply":[{"sessionUpdate":"config_option_update","configOptions":[]}],"emitInitialUpdates":false}`)
	wBadLast, badLastErr := aBadLast.Open(t.Context(), driver.OpenRequest{CWD: pBadLast.cfg.Dir, Epoch: 1})
	require.That(t, wBadLast == nil && errors.Is(badLastErr, driver.ErrUnavailable) && errors.Is(badLastErr, ErrProtocol) && !errors.Is(badLastErr, driver.ErrCreateNotWritten) && pBadLast.countMethod(t, "session/new") == 1, wBadLast, badLastErr, pBadLast.countMethod(t, "session/new"))

	// Direct watermark check: a failed projection must never advance processedCount.
	aWatermark, pWatermark := newTestAdapter(t)
	pWatermark.writeConfig(t, `{"emitInitialUpdates":false}`)
	wWatermark, err := aWatermark.Open(t.Context(), driver.OpenRequest{CWD: pWatermark.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	beforeProc := wWatermark.processedCount()
	_, projErr := wWatermark.projectNotification(Event{
		Method: "session/update",
		Params: json.RawMessage(fmt.Sprintf(`{"sessionId":%q,"update":{"sessionUpdate":"config_option_update","configOptions":[]}}`, wWatermark.Source().Key.ID)),
		Seq:    99,
	})
	require.That(t, errors.Is(projErr, ErrProtocol) && wWatermark.processedCount() == beforeProc, projErr, beforeProc, wWatermark.processedCount())
	require.NoError(t, wWatermark.Close())

	// 5. Pre-publish outQ staging overflow on the final early notification (256 text chunks +
	// 1 IdentityReady = 257 > maxPrePublishOutEvents) fails closed before advancing processed,
	// never publishes a writer, and cleans up with no duplicate creation.
	aStageOver, pStageOver := newTestAdapter(t)
	var stageUpdates []any
	for i := range maxPrePublishOutEvents {
		stageUpdates = append(stageUpdates, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"messageId":     fmt.Sprintf("early_msg_%d", i),
			"content":       map[string]string{"type": "text", "text": "x"},
		})
	}
	stageCfg, err := json.Marshal(map[string]any{
		"updatesBeforeOpenReply": stageUpdates,
		"emitInitialUpdates":     false,
	})
	require.NoError(t, err)
	pStageOver.writeConfig(t, string(stageCfg))
	wStageOver, stageErr := aStageOver.Open(t.Context(), driver.OpenRequest{CWD: pStageOver.cfg.Dir, Epoch: 1})
	require.That(t, wStageOver == nil && errors.Is(stageErr, driver.ErrUnavailable) && errors.Is(stageErr, ErrLimit) && !errors.Is(stageErr, driver.ErrCreateNotWritten) && pStageOver.countMethod(t, "session/new") == 1, wStageOver, stageErr, pStageOver.countMethod(t, "session/new"))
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

	// 4. Lost acknowledgment (caller timeout/cancel after prompt write) reports Unknown + ErrDeliveryUnknown,
	// retains the turn fence so a second prompt cannot mutate settings or write to wire, and absorbs late replies.
	a2, peer2 := newTestAdapter(t)
	peer2.writeConfig(t, `{"holdPrompt":true}`)
	w2, err := a2.Open(t.Context(), driver.OpenRequest{CWD: peer2.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w2.Close()

	ctxA, cancelA := context.WithCancel(t.Context())
	defer cancelA()
	barA := make(chan struct{})
	resA := make(chan struct {
		out PromptOutcome
		err error
	}, 1)
	go func() {
		o, e := w2.SubmitPrompt(ctxA, driver.Input{OperationID: "op-A", Text: "first held", Intent: "next"}, barA)
		resA <- struct {
			out PromptOutcome
			err error
		}{o, e}
	}()
	<-barA
	_, err = w2.client.Call(t.Context(), "fixture/waitHeldPrompt", map[string]string{"sessionId": w2.Source().Key.ID}, nil)
	require.NoError(t, err)
	cancelA()
	gotA := <-resA
	require.That(t, gotA.out.State == driver.Unknown && errors.Is(gotA.err, driver.ErrDeliveryUnknown), gotA)

	setCountBefore := peer2.countMethod(t, "session/set_config_option")
	blockedB, blockedErr := w2.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-B",
		Provider:    DefaultProvider,
		Model:       "gemini-3.1-pro",
		Thinking:    "low",
		Intent:      "next",
		Text:        "must be fenced locally",
	}, nil)
	require.That(t, blockedB.State == driver.NotWritten && errors.Is(blockedErr, driver.ErrBusy), blockedB, blockedErr)
	require.That(t, peer2.countMethod(t, "session/prompt") == 1 && peer2.countMethod(t, "session/set_config_option") == setCountBefore, "fenced writer leaked settings or prompt RPC")

	// Release prompt A so its late reply arrives; writer remains healthy for cleanup and stays fenced against op-C.
	_, err = w2.client.Call(t.Context(), "fixture/release", nil, nil)
	require.NoError(t, err)
	blockedC, blockedCErr := w2.SubmitPrompt(t.Context(), driver.Input{OperationID: "op-C", Text: "still fenced", Intent: "next"}, nil)
	require.That(t, blockedC.State == driver.NotWritten && errors.Is(blockedCErr, driver.ErrBusy) && peer2.countMethod(t, "session/prompt") == 1, blockedC, blockedCErr)

	// 5. Short write on SubmitPrompt closes barrier, preserves ErrUnknown + ErrDeliveryUnknown, and reports State == Unknown.
	aShort, pShort := newTestAdapter(t)
	wShort, err := aShort.Open(t.Context(), driver.OpenRequest{CWD: pShort.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wShort.Close()
	_, err = wShort.client.Call(t.Context(), "fixture/blockStdin", nil, nil)
	require.NoError(t, err)
	shortWriteCtx, shortWriteCancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer shortWriteCancel()
	shortBarrier := make(chan struct{})
	shortOut, shortErr := wShort.SubmitPrompt(shortWriteCtx, driver.Input{
		OperationID: "op-short",
		Text:        strings.Repeat("b", 2<<20),
		Intent:      "next",
	}, shortBarrier)
	select {
	case <-shortBarrier:
	default:
		t.Fatal("missing barrier closure on short write")
	}
	require.That(t, shortOut.State == driver.Unknown && errors.Is(shortErr, ErrUnknown) && errors.Is(shortErr, driver.ErrDeliveryUnknown), shortOut, shortErr)

	// 6. Stale StopOperation for an older finished turn never cancels a subsequent turn;
	// empty stopReason and malformed prompt results report Unknown (never Accepted).
	aStale, pStale := newTestAdapter(t)
	wStale, err := aStale.Open(t.Context(), driver.OpenRequest{CWD: pStale.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wStale.Close()

	turn1Out, err := wStale.SubmitPrompt(t.Context(), driver.Input{OperationID: "turn-1", Text: "fast", Intent: "next"}, nil)
	require.That(t, err == nil && turn1Out.State == driver.Accepted && turn1Out.Outcome == driver.TurnCompleted, turn1Out, err)

	pStale.writeConfig(t, `{"holdPrompt":true}`)
	bar2 := make(chan struct{})
	turn2Ch := make(chan struct {
		out PromptOutcome
		err error
	}, 1)
	go func() {
		o, e := wStale.SubmitPrompt(t.Context(), driver.Input{OperationID: "turn-2", Text: "protected", Intent: "next"}, bar2)
		turn2Ch <- struct {
			out PromptOutcome
			err error
		}{o, e}
	}()
	<-bar2
	_, err = wStale.client.Call(t.Context(), "fixture/waitHeldPrompt", map[string]string{"sessionId": wStale.Source().Key.ID}, nil)
	require.NoError(t, err)

	// Stale stop targeting turn-1 must fail with ErrBusy and send ZERO session/cancel notifications!
	staleStopErr := wStale.StopOperation(t.Context(), "turn-1", "")
	require.That(t, errors.Is(staleStopErr, driver.ErrBusy) && pStale.countMethod(t, "session/cancel") == 0, staleStopErr, pStale.countMethod(t, "session/cancel"))

	_, err = wStale.client.Call(t.Context(), "fixture/release", nil, nil)
	require.NoError(t, err)
	got2 := <-turn2Ch
	require.That(t, got2.err == nil && got2.out.State == driver.Accepted && got2.out.Outcome == driver.TurnCompleted, got2)

	for _, badPromptCfg := range []string{`{"stopReason":""}`, `{"rawPromptResult":"not-an-object"}`} {
		aBad, pBad := newTestAdapter(t)
		pBad.writeConfig(t, badPromptCfg)
		wBad, openErr := aBad.Open(t.Context(), driver.OpenRequest{CWD: pBad.cfg.Dir, Epoch: 1})
		require.NoError(t, openErr)
		badOut, badErr := wBad.SubmitPrompt(t.Context(), driver.Input{OperationID: "op-bad-res", Text: "hi", Intent: "next"}, nil)
		require.That(t, badOut.State == driver.Unknown && errors.Is(badErr, driver.ErrDeliveryUnknown), badPromptCfg, badOut, badErr)
		fencedNext, fencedErr := wBad.SubmitPrompt(t.Context(), driver.Input{OperationID: "op-after-bad", Text: "blocked", Intent: "next"}, nil)
		require.That(t, fencedNext.State == driver.NotWritten && errors.Is(fencedErr, driver.ErrBusy) && pBad.countMethod(t, "session/prompt") == 1, badPromptCfg, fencedNext, fencedErr)
		require.NoError(t, wBad.Close())
	}
}

func TestGroupedOptionsAndOutOfOrderConfigPushRaces(t *testing.T) {
	a, peer := newTestAdapter(t)
	// Case 1 (Before response): Grouped model options + unadvertised boolean option +
	// conflicting push framed BEFORE set_config_option reply: higher-FrameSeq reply ("low") wins.
	peer.writeConfig(t, `{"groupedModels":true,"injectUnadvertisedBoolean":true,"pushConflictingConfigUpdate":"high","conflictBeforeReply":true}`)
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: peer.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	routes, err := w.LiveModels(t.Context(), nil)
	require.That(t, err == nil && len(routes) == 3 && routes[0].ID == "gemini-4-neon", routes, err)

	out, err := w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-causal-before-reply",
		Provider:    DefaultProvider,
		Model:       "gemini-4-neon",
		Thinking:    "low",
		Intent:      "next",
		Text:        "causal before reply",
	}, nil)
	require.That(t, err == nil && out.State == driver.Accepted && w.cfg.Snapshot().CurrentThinking == "low" && peer.countMethod(t, "session/prompt") == 1, out, err)

	// Verify both persisted native conversation state and prompt execution journal reflect "low".
	convBytes, err := os.ReadFile(filepath.Join(peer.cfg.Home, ".gemini", "antigravity-cli", "conversations", w.Source().Key.ID+".json"))
	require.NoError(t, err)
	var savedConv struct {
		Thinking string `json:"thinking"`
		Mode     string `json:"mode"`
		Messages []struct {
			Role     string `json:"role"`
			Thinking string `json:"thinking"`
			Mode     string `json:"mode"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(convBytes, &savedConv))
	require.That(t, savedConv.Thinking == "low" && savedConv.Mode == "default" && len(savedConv.Messages) == 2 && savedConv.Messages[0].Thinking == "low", savedConv)

	// Verify ObserveResponse never clobbers an already-applied higher-FrameSeq notification,
	// AND partial mode-only frame 902 neither discards thinking from full snapshot 901 nor regresses mode 902.
	unitCfg := NewConfigController(w.cfg.Snapshot())
	newerSnap := unitCfg.Snapshot()
	newerSnap.CurrentThinking = "xhigh"
	unitCfg.ObserveNotificationAt(newerSnap, 900)
	olderSnap := unitCfg.Snapshot()
	olderSnap.CurrentThinking = "low"
	unitCfg.ObserveResponse(olderSnap, CallMeta{EventsBefore: 0, FrameSeq: 899})
	require.That(t, unitCfg.Snapshot().CurrentThinking == "xhigh", "older response clobbered newer post-response push")

	deltaCfg := NewConfigController(w.cfg.Snapshot())
	resp901 := deltaCfg.Snapshot()
	resp901.CurrentThinking = "low"
	resp901.CurrentMode = "default"
	deltaCfg.ObserveModeAt("accept-edits", 902)
	deltaCfg.ObserveResponse(resp901, CallMeta{FrameSeq: 901})
	require.That(t, deltaCfg.Snapshot().CurrentThinking == "low" && deltaCfg.Snapshot().CurrentMode == "accept-edits", deltaCfg.Snapshot())

	// Case 2 (After response / ConfirmSettings, BEFORE prompt write):
	// Deterministically inject server pushes (mode drift and thinking drift) at the
	// ConfirmSettings barrier before prompt write -> must revoke confirmation, fail with
	// ErrSettingsUnconfirmed, and write ZERO prompts!
	peer.writeConfig(t, `{}`)
	outModeDrift, errModeDrift := w.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-drift-mode-before-write",
		Provider:    DefaultProvider,
		Model:       "gemini-4-neon",
		Thinking:    "medium",
		Intent:      "next",
		Text:        "must not write under accept-edits",
		ConfirmSettings: func(ctx context.Context, actual string) error {
			require.That(t, actual == "medium", actual)
			_, pushErr := w.client.Call(ctx, "fixture/pushSessionUpdate", map[string]any{
				"sessionId": w.Source().Key.ID,
				"update": map[string]any{
					"sessionUpdate": "current_mode_update",
					"currentModeId": "accept-edits",
				},
			}, nil)
			return pushErr
		},
	}, nil)
	require.That(t, outModeDrift.State == driver.NotWritten && errors.Is(errModeDrift, driver.ErrSettingsUnconfirmed), outModeDrift, errModeDrift)
	require.That(t, w.cfg.Snapshot().CurrentMode == "accept-edits" && peer.countMethod(t, "session/prompt") == 1, w.cfg.Snapshot(), peer.countMethod(t, "session/prompt"))

	// Case 3 (AFTER prompt write):
	// Prompt resets accept-edits back to default, writes session/prompt, and while held
	// (after <-written) a server mode update arrives: in-flight prompt finishes cleanly,
	// and subsequent state reflects the post-write update.
	peer.writeConfig(t, `{"holdPrompt":true}`)
	written := make(chan struct{})
	resAfter := make(chan struct {
		out PromptOutcome
		err error
	}, 1)
	go func() {
		o, e := w.SubmitPrompt(t.Context(), driver.Input{
			OperationID: "op-push-after-write",
			Provider:    DefaultProvider,
			Model:       "gemini-4-neon",
			Thinking:    "medium",
			Intent:      "next",
			Text:        "written before drift",
		}, written)
		resAfter <- struct {
			out PromptOutcome
			err error
		}{o, e}
	}()
	<-written
	_, err = w.client.Call(t.Context(), "fixture/waitHeldPrompt", map[string]string{"sessionId": w.Source().Key.ID}, nil)
	require.NoError(t, err)
	_, err = w.client.Call(t.Context(), "fixture/pushSessionUpdate", map[string]any{
		"sessionId": w.Source().Key.ID,
		"update": map[string]any{
			"sessionUpdate": "current_mode_update",
			"currentModeId": "plan",
		},
	}, nil)
	require.NoError(t, err)
	require.NoError(t, w.drainThrough(t.Context(), w.client.Received()))
	require.That(t, w.cfg.Snapshot().CurrentMode == "plan", w.cfg.Snapshot())

	_, err = w.client.Call(t.Context(), "fixture/release", nil, nil)
	require.NoError(t, err)
	gotAfter := <-resAfter
	require.That(t, gotAfter.err == nil && gotAfter.out.State == driver.Accepted && peer.countMethod(t, "session/prompt") == 2, gotAfter)

	// Case 4: Mode drift when configOptions omitted the mode select control must still
	// reject prompt delivery fail-closed until safe default mode is attested again.
	aNoMode, pNoMode := newTestAdapter(t)
	wNoMode, err := aNoMode.Open(t.Context(), driver.OpenRequest{CWD: pNoMode.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wNoMode.Close()
	sidNoMode := wNoMode.Source().Key.ID
	_, err = wNoMode.client.Call(t.Context(), "fixture/pushSessionUpdate", map[string]any{
		"sessionId": sidNoMode,
		"update": map[string]any{
			"sessionUpdate": "config_option_update",
			"configOptions": []any{
				map[string]any{
					"id":           "model",
					"type":         "select",
					"currentValue": "gemini-4-neon",
					"options":      []any{map[string]string{"value": "gemini-4-neon", "name": "Neon"}},
				},
			},
		},
	}, nil)
	require.NoError(t, err)
	noModeOut, noModeErr := wNoMode.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "op-mode-without-option",
		Text:        "must block",
		Intent:      "next",
		ConfirmSettings: func(ctx context.Context, _ string) error {
			_, e := wNoMode.client.Call(ctx, "fixture/pushSessionUpdate", map[string]any{
				"sessionId": sidNoMode,
				"update":    map[string]string{"sessionUpdate": "current_mode_update", "currentModeId": "accept-edits"},
			}, nil)
			return e
		},
	}, nil)
	require.That(t, noModeOut.State == driver.NotWritten && errors.Is(noModeErr, driver.ErrSettingsUnconfirmed) && pNoMode.countMethod(t, "session/prompt") == 0, noModeOut, noModeErr)
	// Subsequent attempt while mode remains accept-edits without a mode option also fails closed.
	stillBlocked, stillErr := wNoMode.SubmitPrompt(t.Context(), driver.Input{OperationID: "op-still-blocked", Text: "blocked", Intent: "next"}, nil)
	require.That(t, stillBlocked.State == driver.NotWritten && errors.Is(stillErr, driver.ErrSettingsUnconfirmed) && pNoMode.countMethod(t, "session/prompt") == 0, stillBlocked, stillErr)

	// Case 5: Unparseable/lost set_config_option reply marks cached snapshot dirty so a
	// follow-up prompt cannot attest stale cached settings until a valid push restores truth.
	aDirty, pDirty := newTestAdapter(t)
	wDirty, err := aDirty.Open(t.Context(), driver.OpenRequest{CWD: pDirty.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wDirty.Close()
	pDirty.writeConfig(t, `{"models":[{"id":"gemini-4-neon","name":"","thinking":["low","high"],"defaultThinking":"high"}]}`)
	dFirst, dFirstErr := wDirty.SubmitPrompt(t.Context(), driver.Input{OperationID: "dirty-1", Text: "x", Thinking: "low", Intent: "next"}, nil)
	require.That(t, dFirst.State == driver.NotWritten && errors.Is(dFirstErr, driver.ErrSettingsUnconfirmed) && pDirty.countMethod(t, "session/prompt") == 0, dFirst, dFirstErr)

	pDirty.writeConfig(t, `{}`)
	witnessCalled := false
	dSecond, dSecondErr := wDirty.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "dirty-2",
		Text:        "y",
		Intent:      "next",
		ConfirmSettings: func(context.Context, string) error {
			witnessCalled = true
			return nil
		},
	}, nil)
	require.That(t, dSecond.State == driver.NotWritten && errors.Is(dSecondErr, driver.ErrSettingsUnconfirmed) && !witnessCalled && pDirty.countMethod(t, "session/prompt") == 0, dSecond, dSecondErr)

	// Once a valid config_option_update arrives reporting true native state ("low"), dirty state clears.
	_, err = wDirty.client.Call(t.Context(), "fixture/pushSessionUpdate", map[string]any{
		"sessionId": wDirty.Source().Key.ID,
		"update": map[string]any{
			"sessionUpdate": "config_option_update",
			"configOptions": []any{
				map[string]any{
					"id":           "model",
					"type":         "select",
					"currentValue": "gemini-4-neon",
					"options":      []any{map[string]string{"value": "gemini-4-neon", "name": "Gemini Neon"}},
				},
				map[string]any{
					"id":           "thought_level",
					"type":         "select",
					"currentValue": "low",
					"options":      []any{map[string]string{"value": "low", "name": "Low"}, map[string]string{"value": "high", "name": "High"}},
				},
				map[string]any{
					"id":           "mode",
					"type":         "select",
					"currentValue": "default",
					"options":      []any{map[string]string{"value": "default", "name": "Default"}},
				},
			},
		},
	}, nil)
	require.NoError(t, err)
	var recoveredThinking string
	dThird, dThirdErr := wDirty.SubmitPrompt(t.Context(), driver.Input{
		OperationID: "dirty-recovered",
		Text:        "recovered",
		Intent:      "next",
		ConfirmSettings: func(_ context.Context, th string) error {
			recoveredThinking = th
			return nil
		},
	}, nil)
	require.That(t, dThirdErr == nil && dThird.State == driver.Accepted && recoveredThinking == "low" && pDirty.countMethod(t, "session/prompt") == 1, dThird, dThirdErr, recoveredThinking)
}

type pauseFirstDoneCtx struct {
	context.Context
	once    sync.Once
	reached chan struct{}
	release chan struct{}
}

func (c *pauseFirstDoneCtx) Done() <-chan struct{} {
	c.once.Do(func() {
		close(c.reached)
		<-c.release
	})
	return c.Context.Done()
}

func TestWriteBoundaryMutualExclusionAndStopGenerationIsolation(t *testing.T) {
	// 1. Pre-write StopOperation succeeds while SubmitPrompt is paused inside preCheck:
	// mutual exclusion at the w.mu commit point ensures ZERO prompts and ZERO cancels are written,
	// and the writer remains usable for a subsequent prompt.
	a, p := newTestAdapter(t)
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: p.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	<-w.client.gate
	doneStopRace := make(chan struct {
		out PromptOutcome
		err error
	}, 1)
	go func() {
		o, e := w.SubmitPrompt(t.Context(), driver.Input{OperationID: "stop-race-a", Text: "must not write", Intent: "next"}, nil)
		doneStopRace <- struct {
			out PromptOutcome
			err error
		}{o, e}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		w.client.mu.Lock()
		n := len(w.client.pending)
		w.client.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			w.client.gate <- struct{}{}
			t.Fatal("SubmitPrompt did not enter callStatusWritten")
		}
		time.Sleep(time.Millisecond)
	}
	w.cfg.mu.Lock()
	w.client.gate <- struct{}{}
	time.Sleep(5 * time.Millisecond)

	require.NoError(t, w.StopOperation(t.Context(), "stop-race-a", ""))
	w.cfg.mu.Unlock()

	gotStopRace := <-doneStopRace
	require.That(t, gotStopRace.out.State == driver.NotWritten && errors.Is(gotStopRace.err, context.Canceled), gotStopRace)
	require.That(t, p.countMethod(t, "session/prompt") == 0 && p.countMethod(t, "session/cancel") == 0, p.journalEntries(t))

	// Positive follow-up after pre-write cancellation succeeds cleanly.
	followOut, followErr := w.SubmitPrompt(t.Context(), driver.Input{OperationID: "after-pre-stop", Text: "ok", Intent: "next"}, nil)
	require.That(t, followErr == nil && followOut.State == driver.Accepted && p.countMethod(t, "session/prompt") == 1, followOut, followErr)

	// 2. Ingress mode drift arriving at the write boundary (paused on cfg.mu OR w.mu before commit)
	// drains and aborts with NotWritten + ErrSettingsUnconfirmed and ZERO prompt writes.
	for _, lockName := range []string{"cfg.mu", "w.mu"} {
		t.Run(lockName, func(t *testing.T) {
			aDrift, pDrift := newTestAdapter(t)
			wDrift, openErr := aDrift.Open(t.Context(), driver.OpenRequest{CWD: pDrift.cfg.Dir, Epoch: 1})
			require.NoError(t, openErr)
			defer wDrift.Close()

			<-wDrift.client.gate
			barrier := make(chan struct{})
			doneDrift := make(chan struct {
				out PromptOutcome
				err error
			}, 1)
			go func() {
				o, e := wDrift.SubmitPrompt(t.Context(), driver.Input{OperationID: "boundary-drift", Text: "blocked", Intent: "next"}, barrier)
				doneDrift <- struct {
					out PromptOutcome
					err error
				}{o, e}
			}()
			waitDeadline := time.Now().Add(2 * time.Second)
			for {
				wDrift.client.mu.Lock()
				n := len(wDrift.client.pending)
				wDrift.client.mu.Unlock()
				if n == 1 {
					break
				}
				if time.Now().After(waitDeadline) {
					wDrift.client.gate <- struct{}{}
					t.Fatal("SubmitPrompt did not enter callStatusWritten")
				}
				time.Sleep(time.Millisecond)
			}

			var unlock func()
			if lockName == "cfg.mu" {
				wDrift.cfg.mu.Lock()
				unlock = wDrift.cfg.mu.Unlock
			} else {
				wDrift.mu.Lock()
				unlock = wDrift.mu.Unlock
			}
			wDrift.client.gate <- struct{}{}
			time.Sleep(5 * time.Millisecond)

			before := wDrift.client.Received()
			driftFrame := fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"current_mode_update","currentModeId":"accept-edits"}}}`, wDrift.Source().Key.ID)
			require.NoError(t, wDrift.client.frame([]byte(driftFrame)))
			select {
			case <-barrier:
				unlock()
				t.Fatal("write barrier closed prematurely before commit lock released")
			default:
			}
			require.That(t, wDrift.client.Received() > before && pDrift.countMethod(t, "session/prompt") == 0, before, wDrift.client.Received())
			unlock()

			gotDrift := <-doneDrift
			require.That(t, gotDrift.out.State == driver.NotWritten && errors.Is(gotDrift.err, driver.ErrSettingsUnconfirmed) && pDrift.countMethod(t, "session/prompt") == 0, gotDrift)
		})
	}

	// 3. Untargeted Stop(ctx) freezes the active turn generation on entry so a delayed
	// Stop from Turn A never cancels Turn B after Turn A completes.
	aCross, pCross := newTestAdapter(t)
	pCross.writeConfig(t, `{"holdPrompt":true}`)
	wCross, err := aCross.Open(t.Context(), driver.OpenRequest{CWD: pCross.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wCross.Close()

	barA := make(chan struct{})
	doneA := make(chan PromptOutcome, 1)
	go func() {
		o, _ := wCross.SubmitPrompt(t.Context(), driver.Input{OperationID: "A", Text: "turn A", Intent: "next"}, barA)
		doneA <- o
	}()
	<-barA
	_, err = wCross.client.Call(t.Context(), "fixture/waitHeldPrompt", map[string]string{"sessionId": wCross.Source().Key.ID}, nil)
	require.NoError(t, err)

	pauseCtx := &pauseFirstDoneCtx{
		Context: t.Context(),
		reached: make(chan struct{}),
		release: make(chan struct{}),
	}
	stopADone := make(chan error, 1)
	go func() {
		stopADone <- wCross.Stop(pauseCtx)
	}()
	<-pauseCtx.reached

	_, err = wCross.client.Call(t.Context(), "fixture/release", nil, nil)
	require.NoError(t, err)
	require.That(t, (<-doneA).Outcome == driver.TurnCompleted, "Turn A failed to complete")

	barB := make(chan struct{})
	doneB := make(chan PromptOutcome, 1)
	go func() {
		o, _ := wCross.SubmitPrompt(t.Context(), driver.Input{OperationID: "B", Text: "turn B", Intent: "next"}, barB)
		doneB <- o
	}()
	<-barB
	_, err = wCross.client.Call(t.Context(), "fixture/waitHeldPrompt", map[string]string{"sessionId": wCross.Source().Key.ID}, nil)
	require.NoError(t, err)

	close(pauseCtx.release)
	require.NoError(t, <-stopADone)

	_, err = wCross.client.Call(t.Context(), "fixture/release", nil, nil)
	require.NoError(t, err)
	outB := <-doneB
	require.That(t, outB.State == driver.Accepted && outB.Outcome == driver.TurnCompleted && pCross.countMethod(t, "session/cancel") == 0, outB, pCross.countMethod(t, "session/cancel"))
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

func TestDelayedPreMutationConfigAndNoReplyInvalidationBounds(t *testing.T) {
	fullConfigFrame := func(sid, thinking, mode string) []byte {
		return []byte(fmt.Sprintf(
			`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"config_option_update","configOptions":[{"id":"model","type":"select","currentValue":"gemini-4-neon","options":[{"value":"gemini-4-neon","name":"Neon"}]},{"id":"thought_level","type":"select","currentValue":%q,"options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]},{"id":"mode","type":"select","currentValue":%q,"options":[{"value":"default","name":"Default"},{"value":"accept-edits","name":"Accept"}]}]}}}`,
			sid, thinking, mode,
		))
	}
	modeDeltaFrame := func(sid, mode string) []byte {
		return []byte(fmt.Sprintf(
			`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"current_mode_update","currentModeId":%q}}}`,
			sid, mode,
		))
	}

	// 1. Locatable failed setter response (meta.FrameSeq > 0): delayed pre-mutation full
	// snapshot and mode delta must not clear optionsDirty or trigger confirmation.
	a, p := newTestAdapter(t)
	p.writeConfig(t, `{"emitInitialUpdates":false}`)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	w, err := a.Open(ctx, driver.OpenRequest{CWD: p.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()
	<-w.Events()
	p.writeConfig(t, `{"models":[{"id":"gemini-4-neon","name":"","thinking":["low","high"],"defaultThinking":"high"}]}`)

	<-w.client.gate
	first := make(chan error, 1)
	go func() {
		_, e := w.SubmitPrompt(ctx, driver.Input{OperationID: "one", Text: "x", Thinking: "low"}, nil)
		first <- e
	}()
	for {
		w.client.mu.Lock()
		waiting := len(w.client.pending) == 1
		w.client.mu.Unlock()
		if waiting {
			break
		}
		if ctx.Err() != nil {
			w.client.gate <- struct{}{}
			t.Fatal(ctx.Err())
		}
		runtime.Gosched()
	}

	w.proj.mu.Lock()
	require.NoError(t, w.client.frame(fullConfigFrame(w.Source().Key.ID, "high", "default")))
	require.NoError(t, w.client.frame(modeDeltaFrame(w.Source().Key.ID, "default")))
	w.client.gate <- struct{}{}
	err = <-first
	w.proj.mu.Unlock()
	require.That(t, errors.Is(err, driver.ErrSettingsUnconfirmed) && p.countMethod(t, "session/set_config_option") == 1, err)
	require.NoError(t, w.drainThrough(ctx, w.client.Received()))

	p.writeConfig(t, `{}`)
	witness := ""
	out, err := w.SubmitPrompt(ctx, driver.Input{
		OperationID: "two",
		Text:        "y",
		ConfirmSettings: func(_ context.Context, v string) error {
			witness = v
			return nil
		},
	}, nil)
	require.That(t, witness == "" && p.countMethod(t, "session/prompt") == 0 && out.State == driver.NotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed), witness, out, err)

	// Fresh full snapshot arriving after the failure boundary restores truth and unlocks delivery.
	_, err = w.client.Call(ctx, "fixture/pushSessionUpdate", map[string]any{
		"sessionId": w.Source().Key.ID,
		"update": map[string]any{
			"sessionUpdate": "config_option_update",
			"configOptions": []any{
				map[string]any{"id": "model", "type": "select", "currentValue": "gemini-4-neon", "options": []any{map[string]string{"value": "gemini-4-neon", "name": "Neon"}}},
				map[string]any{"id": "thought_level", "type": "select", "currentValue": "low", "options": []any{map[string]string{"value": "low", "name": "Low"}, map[string]string{"value": "high", "name": "High"}}},
				map[string]any{"id": "mode", "type": "select", "currentValue": "default", "options": []any{map[string]string{"value": "default", "name": "Default"}}},
			},
		},
	}, nil)
	require.NoError(t, err)
	outRec, errRec := w.SubmitPrompt(ctx, driver.Input{
		OperationID: "three-recovered",
		Text:        "z",
		ConfirmSettings: func(_ context.Context, v string) error {
			witness = v
			return nil
		},
	}, nil)
	require.That(t, errRec == nil && outRec.State == driver.Accepted && witness == "low" && p.countMethod(t, "session/prompt") == 1, outRec, errRec, witness)
	var effective any
	for _, entry := range p.journalEntries(t) {
		if entry["method"] == "session/prompt:state" {
			effective = entry["thinking"]
		}
	}
	require.That(t, effective == "low", effective)

	// 2. Mode setter failure: delayed pre-mutation mode delta and full snapshot must not unlock modeDirty.
	aMode, pMode := newTestAdapter(t)
	pMode.writeConfig(t, `{"emitInitialUpdates":false}`)
	wMode, err := aMode.Open(ctx, driver.OpenRequest{CWD: pMode.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wMode.Close()
	<-wMode.Events()
	_, err = wMode.client.Call(ctx, "fixture/pushSessionUpdate", map[string]any{
		"sessionId": wMode.Source().Key.ID,
		"update":    map[string]string{"sessionUpdate": "current_mode_update", "currentModeId": "accept-edits"},
	}, nil)
	require.NoError(t, err)
	pMode.writeConfig(t, `{"models":[{"id":"gemini-4-neon","name":"","thinking":["low","high"],"defaultThinking":"high"}]}`)

	<-wMode.client.gate
	modeFirst := make(chan error, 1)
	go func() {
		_, e := wMode.SubmitPrompt(ctx, driver.Input{OperationID: "m1", Text: "x"}, nil)
		modeFirst <- e
	}()
	for {
		wMode.client.mu.Lock()
		waiting := len(wMode.client.pending) == 1
		wMode.client.mu.Unlock()
		if waiting {
			break
		}
		runtime.Gosched()
	}
	wMode.proj.mu.Lock()
	require.NoError(t, wMode.client.frame(modeDeltaFrame(wMode.Source().Key.ID, "default")))
	require.NoError(t, wMode.client.frame(fullConfigFrame(wMode.Source().Key.ID, "high", "default")))
	wMode.client.gate <- struct{}{}
	err = <-modeFirst
	wMode.proj.mu.Unlock()
	require.That(t, errors.Is(err, driver.ErrSettingsUnconfirmed), err)
	require.NoError(t, wMode.drainThrough(ctx, wMode.client.Received()))

	pMode.writeConfig(t, `{}`)
	modeWitness := false
	modeOut, modeErr := wMode.SubmitPrompt(ctx, driver.Input{
		OperationID: "m2",
		Text:        "y",
		ConfirmSettings: func(context.Context, string) error {
			modeWitness = true
			return nil
		},
	}, nil)
	require.That(t, !modeWitness && pMode.countMethod(t, "session/prompt") == 0 && modeOut.State == driver.NotWritten && errors.Is(modeErr, driver.ErrSettingsUnconfirmed), modeWitness, modeOut, modeErr)

	// 3. No locatable setter reply (meta.FrameSeq == 0): already-queued old snapshot and old
	// mode delta must not unlock dirty, while a subsequent fresh full snapshot recovers.
	aNoRep, pNoRep := newTestAdapter(t)
	pNoRep.writeConfig(t, `{"emitInitialUpdates":false,"dropSetConfigReply":true,"models":[{"id":"gemini-4-neon","name":"Neon","thinking":["low","high"],"defaultThinking":"high"}]}`)
	wNoRep, err := aNoRep.Open(ctx, driver.OpenRequest{CWD: pNoRep.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wNoRep.Close()
	<-wNoRep.Events()

	<-wNoRep.client.gate
	shortCtx, shortCancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer shortCancel()
	noRepFirst := make(chan error, 1)
	go func() {
		_, e := wNoRep.SubmitPrompt(shortCtx, driver.Input{OperationID: "nr1", Text: "x", Thinking: "low"}, nil)
		noRepFirst <- e
	}()
	for {
		wNoRep.client.mu.Lock()
		waiting := len(wNoRep.client.pending) == 1
		wNoRep.client.mu.Unlock()
		if waiting {
			break
		}
		runtime.Gosched()
	}
	wNoRep.proj.mu.Lock()
	require.NoError(t, wNoRep.client.frame(fullConfigFrame(wNoRep.Source().Key.ID, "high", "default")))
	require.NoError(t, wNoRep.client.frame(modeDeltaFrame(wNoRep.Source().Key.ID, "default")))
	wNoRep.client.gate <- struct{}{}
	err = <-noRepFirst
	wNoRep.proj.mu.Unlock()
	require.That(t, errors.Is(err, driver.ErrSettingsUnconfirmed), err)
	require.NoError(t, wNoRep.drainThrough(ctx, wNoRep.client.Received()))

	pNoRep.writeConfig(t, `{"models":[{"id":"gemini-4-neon","name":"Neon","thinking":["low","high"],"defaultThinking":"high"}]}`)
	noRepWitness := ""
	noRepOut, noRepErr := wNoRep.SubmitPrompt(ctx, driver.Input{
		OperationID: "nr2",
		Text:        "y",
		ConfirmSettings: func(_ context.Context, v string) error {
			noRepWitness = v
			return nil
		},
	}, nil)
	require.That(t, noRepWitness == "" && pNoRep.countMethod(t, "session/prompt") == 0 && noRepOut.State == driver.NotWritten && errors.Is(noRepErr, driver.ErrSettingsUnconfirmed), noRepWitness, noRepOut, noRepErr)

	_, err = wNoRep.client.Call(ctx, "fixture/pushSessionUpdate", map[string]any{
		"sessionId": wNoRep.Source().Key.ID,
		"update": map[string]any{
			"sessionUpdate": "config_option_update",
			"configOptions": []any{
				map[string]any{"id": "model", "type": "select", "currentValue": "gemini-4-neon", "options": []any{map[string]string{"value": "gemini-4-neon", "name": "Neon"}}},
				map[string]any{"id": "thought_level", "type": "select", "currentValue": "low", "options": []any{map[string]string{"value": "low", "name": "Low"}, map[string]string{"value": "high", "name": "High"}}},
				map[string]any{"id": "mode", "type": "select", "currentValue": "default", "options": []any{map[string]string{"value": "default", "name": "Default"}}},
			},
		},
	}, nil)
	require.NoError(t, err)
	noRepRecOut, noRepRecErr := wNoRep.SubmitPrompt(ctx, driver.Input{
		OperationID: "nr3-recovered",
		Text:        "z",
		ConfirmSettings: func(_ context.Context, v string) error {
			noRepWitness = v
			return nil
		},
	}, nil)
	require.That(t, noRepRecErr == nil && noRepRecOut.State == driver.Accepted && noRepWitness == "low" && pNoRep.countMethod(t, "session/prompt") == 1, noRepRecOut, noRepRecErr, noRepWitness)

	// 4. Late reply to a timed-out setter arriving after an intervening pre-mutation push
	// still invalidates or updates ConfigController at the late response's FrameSeq.
	aLate, pLate := newTestAdapter(t)
	pLate.writeConfig(t, `{"emitInitialUpdates":false,"dropSetConfigReply":true,"models":[{"id":"gemini-4-neon","name":"Neon","thinking":["low","high"],"defaultThinking":"high"}]}`)
	wLate, err := aLate.Open(ctx, driver.OpenRequest{CWD: pLate.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer wLate.Close()
	<-wLate.Events()

	lateShortCtx, lateShortCancel := context.WithTimeout(ctx, 35*time.Millisecond)
	defer lateShortCancel()
	_, lateFirstErr := wLate.SubmitPrompt(lateShortCtx, driver.Input{OperationID: "late-1", Text: "x", Thinking: "low"}, nil)
	require.That(t, errors.Is(lateFirstErr, driver.ErrSettingsUnconfirmed), lateFirstErr)

	wLate.client.mu.Lock()
	var lateReqID int64
	for id := range wLate.client.late {
		lateReqID = id
	}
	wLate.client.mu.Unlock()
	require.That(t, lateReqID > 0, "expected late setter callback to be registered")

	// Simulate a pre-mutation "high" notification arriving after timeout, followed by the
	// late malformed setter response for lateReqID.
	require.NoError(t, wLate.client.frame(fullConfigFrame(wLate.Source().Key.ID, "high", "default")))
	require.NoError(t, wLate.drainThrough(ctx, wLate.client.Received()))
	require.NoError(t, wLate.client.frame([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"configOptions":[]}}`, lateReqID))))

	lateWitness := ""
	lateSecondOut, lateSecondErr := wLate.SubmitPrompt(ctx, driver.Input{
		OperationID: "late-2",
		Text:        "y",
		ConfirmSettings: func(_ context.Context, v string) error {
			lateWitness = v
			return nil
		},
	}, nil)
	require.That(t, lateWitness == "" && pLate.countMethod(t, "session/prompt") == 0 && lateSecondOut.State == driver.NotWritten && errors.Is(lateSecondErr, driver.ErrSettingsUnconfirmed), lateWitness, lateSecondOut, lateSecondErr)
}

func TestMultiTurnSettingsSwitchPreservesConversationHistory(t *testing.T) {
	a, p := newTestAdapter(t)
	w, err := a.Open(t.Context(), driver.OpenRequest{CWD: p.cfg.Dir, Epoch: 1})
	require.NoError(t, err)
	defer w.Close()

	sid := w.Source().Key.ID
	convFile := filepath.Join(p.cfg.Home, ".gemini", "antigravity-cli", "conversations", sid+".json")

	turns := []struct {
		op       string
		text     string
		thinking string
	}{
		{op: "turn-1", text: "first-low", thinking: "low"},
		{op: "turn-2", text: "second-high", thinking: "high"},
	}
	for i, tc := range turns {
		out, e := w.SubmitPrompt(t.Context(), driver.Input{
			OperationID: tc.op,
			Text:        tc.text,
			Thinking:    tc.thinking,
			Intent:      "next",
		}, nil)
		require.That(t, e == nil && out.State == driver.Accepted, i, out, e)

		data, e := os.ReadFile(convFile)
		require.NoError(t, e)
		var state struct {
			Title    string `json:"title"`
			Listed   bool   `json:"listed"`
			Thinking string `json:"thinking"`
			Messages []struct {
				Role     string `json:"role"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
				Mode     string `json:"mode"`
			} `json:"messages"`
		}
		require.NoError(t, json.Unmarshal(data, &state))
		require.That(t, state.Listed && state.Title == "first-low" && state.Thinking == tc.thinking && len(state.Messages) == 2*(i+1), i, state)
	}

	// Verify exact native delivery sequence in journal and exact persisted message order.
	var deliveredThinking []string
	for _, entry := range p.journalEntries(t) {
		if entry["method"] == "session/prompt:state" {
			th, _ := entry["thinking"].(string)
			deliveredThinking = append(deliveredThinking, th)
		}
	}
	require.That(t, len(deliveredThinking) == 2 && deliveredThinking[0] == "low" && deliveredThinking[1] == "high", deliveredThinking)

	data, err := os.ReadFile(convFile)
	require.NoError(t, err)
	var finalState struct {
		Title    string `json:"title"`
		Listed   bool   `json:"listed"`
		Messages []struct {
			Role     string `json:"role"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(data, &finalState))
	require.That(t, finalState.Title == "first-low" && finalState.Listed && len(finalState.Messages) == 4, finalState)
	require.That(t, finalState.Messages[0].Role == "user" && finalState.Messages[0].Text == "first-low" && finalState.Messages[0].Thinking == "low", finalState.Messages[0])
	require.That(t, finalState.Messages[1].Role == "assistant" && finalState.Messages[1].Text == "reply:first-low" && finalState.Messages[1].Thinking == "low", finalState.Messages[1])
	require.That(t, finalState.Messages[2].Role == "user" && finalState.Messages[2].Text == "second-high" && finalState.Messages[2].Thinking == "high", finalState.Messages[2])
	require.That(t, finalState.Messages[3].Role == "assistant" && finalState.Messages[3].Text == "reply:second-high" && finalState.Messages[3].Thinking == "high", finalState.Messages[3])

	var listRes struct {
		Sessions []struct {
			SessionID string `json:"sessionId"`
			Title     string `json:"title"`
		} `json:"sessions"`
	}
	_, err = w.client.Call(t.Context(), "session/list", map[string]string{"cwd": p.cfg.Dir}, &listRes)
	require.NoError(t, err)
	require.That(t, len(listRes.Sessions) == 1 && listRes.Sessions[0].SessionID == sid && listRes.Sessions[0].Title == "first-low", listRes)
}
