package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/daemon/notify"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReloadConcurrencyAndClose(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, NoPlanUsage: true})
	require.NoError(t, err)
	closed := false
	defer func() {
		if !closed {
			s.Close()
		}
	}()
	p := &peer{s: s, ctx: t.Context(), out: make(chan outgoing, 4)}
	// An incoming request cannot pile up behind SIGHUP or another client.
	s.reloadMu.Lock()
	s.dispatch(p, proto.Frame{ID: 1, Method: proto.MethodDaemonReload})
	s.reloadMu.Unlock()
	var f proto.Frame
	require.NoError(t, json.Unmarshal((<-p.out).data, &f))
	require.That(t, f.ID == 1 && f.Error != nil && f.Error.Code == proto.CodeBusy, f)
	// Pin publication while the reload is in progress: dispatch must return
	// immediately, an overlapping request is rejected and Close joins it.
	s.mu.Lock()
	s.dispatch(p, proto.Frame{ID: 2, Method: proto.MethodDaemonReload})
	s.dispatch(p, proto.Frame{ID: 3, Method: proto.MethodDaemonReload})
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	s.mu.Unlock()
	closed = true
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown stalled during reload")
	}
	f = proto.Frame{}
	require.NoError(t, json.Unmarshal((<-p.out).data, &f))
	require.That(t, f.ID == 3 && f.Error != nil && f.Error.Code == proto.CodeBusy, f)
	require.That(t, len(p.out) == 1 && s.Reload() != nil, "reload outlived shutdown")
}

func TestReloadSettingsAndCancelWebhook(t *testing.T) {
	started := make(chan struct{}, 3)
	stopped := make(chan struct{}, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev notify.Event
		if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
			t.Error(err)
		}
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			stopped <- struct{}{}
		case <-time.After(5 * time.Second):
			t.Error("old request not cancelled")
		}
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "state")
	cfg := notify.Config{Webhook: &notify.WebhookConfig{URL: srv.URL}}
	s, err := New(Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, Notify: cfg})
	require.NoError(t, err)
	defer s.Close()
	file := filepath.Join(dir, proto.DaemonConfigFile)
	before := s.settings.Load()
	require.That(t, before.handoffLimit == handoff.DefaultBudget, before.handoffLimit)
	// A change in a different setting must not restart the webhook workers.
	require.NoError(t, os.WriteFile(file, marshal(map[string]any{"notify": cfg, "handoff": map[string]int{"maxBytes": 65536}}), 0600))
	require.NoError(t, s.Reload())
	after := s.settings.Load()
	require.That(t, after.notifier == before.notifier && after.handoffLimit == 65536, "notifier or budget mismatch")
	require.NoError(t, os.WriteFile(file, []byte(`{"handoff":{"maxBytes":-1}}`), 0600))
	require.That(t, s.Reload() != nil && s.settings.Load() == after, "invalid config replaced settings")
	// Fill both workers and leave a third event queued, then disable delivery.
	for range 3 {
		after.notifier.Send(notify.Event{Event: "turn.completed"})
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("webhook not started")
		}
	}
	require.NoError(t, os.WriteFile(file, []byte(`{}`), 0600))
	require.NoError(t, s.Reload())
	for range 2 {
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Fatal("old webhook request still running")
		}
	}
	last := s.settings.Load()
	require.That(t, last.notifier == nil && last.handoffLimit == handoff.DefaultBudget && len(started) == 0, "old event delivered or limit not reset")
}
