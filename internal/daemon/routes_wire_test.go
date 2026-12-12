//go:build linux

package daemon_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
)

// This checks the subprocess's audit, not a second assertion on the WS reply.
func TestMultiBackendRoutePiWire(t *testing.T) {
	f := setup(t, 0)
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model"}, map[string]any{"id": "fixture-second", "thinkingLevelMap": map[string]any{"low": "low", "high": "high"}}}}}})
	w := f.connect(t)
	w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	var preview proto.ModelsPreviewResult
	w.call(proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root}, &preview)
	if len(preview.Routes) != 2 {
		t.Fatal(preview)
	}
	a, b := preview.Routes[0], preview.Routes[1]
	var opened proto.SessionOpened
	w.call(proto.MethodSessionNew, proto.SessionNewParams{RouteID: a.RouteID, CreationID: "pi-draft", Cwd: f.root}, &opened)
	m := w.snapshot(opened.Session.Session).Meta
	var selection proto.SelectionResult
	w.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: m.Session, RouteID: b.RouteID, ExpectedSelectionVersion: &m.SelectionVersion}, &selection)
	w.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: m.Session, RouteID: b.RouteID, Thinking: "low", ExpectedSelectionVersion: &selection.SelectionVersion}, &selection)
	var op proto.OperationStatus
	v := proto.SubmitParams{OperationID: "pi-once", RouteID: b.RouteID, Session: m.Session, ExpectedSelectionVersion: &selection.SelectionVersion, Intent: "next", Text: "fixture input"}
	w.call(proto.MethodSessionSubmit, v, &op)
	if op.State != "accepted" {
		t.Fatal(op)
	}
	w.call(proto.MethodSessionSubmit, v, &op)
	log, err := os.Open(filepath.Join(f.root, "wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	sc := bufio.NewScanner(log)
	count := 0
	for sc.Scan() {
		var row struct{ Kind, Model, Thinking string }
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		if row.Kind == "settings_at_prompt" {
			count++
			if row.Model != b.Model || row.Thinking != "low" {
				t.Fatal(row)
			}
		}
	}
	if sc.Err() != nil || count != 1 {
		t.Fatal(count, sc.Err())
	}
}

func TestMultiBackendRoutedLegacyBinding(t *testing.T) {
	f := setup(t, 0)
	legacy, routed := f.connect(t), f.connect(t)
	old := legacy.create()
	routed.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	var opened proto.SessionOpened
	routed.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: old.File}, &opened)
	if opened.Session.Session != old.Session || opened.Session.NativeID != old.NativeID {
		t.Fatal(opened, old)
	}
	var models proto.ModelsResult
	routed.call(proto.MethodSessionModels, proto.SessionRef{Session: old.Session}, &models)
	if len(models.Routes) != 2 || len(models.Models) != 2 || models.Current.ID == "" {
		t.Fatal(models)
	}
	r := models.Routes[1]
	var ver proto.SelectionResult
	routed.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: old.Session, RouteID: r.RouteID, ExpectedSelectionVersion: &opened.Session.SelectionVersion}, &ver)
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionPrompt, proto.PromptParams{Session: old.Session, Text: "must not dispatch"})
	legacy.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: old.File, Force: true})
	var op proto.OperationStatus
	routed.call(proto.MethodSessionSubmit, proto.SubmitParams{Session: old.Session, RouteID: r.RouteID, OperationID: "adopt", Intent: "next", ExpectedSelectionVersion: &ver.SelectionVersion, Text: "routed"}, &op)
	if op.State != "accepted" || starts(t, f.root) != 1 {
		t.Fatal(op, starts(t, f.root))
	}
	routed.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: old.File}, &opened)
	if opened.Session.Session != old.Session || opened.Session.NativeID != old.NativeID {
		t.Fatal(opened)
	}
}

func TestMultiBackendRouteRecoveryWire(t *testing.T) {
	cwd := t.TempDir()
	store := filepath.Join(cwd, "state")
	fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "store", Models: []driver.Model{{Provider: "p", ID: "m"}}})
	reg, e := driver.NewRegistry(driver.Instance{ID: "native", Kind: "fake", Driver: fk, Health: driver.Ready})
	if e != nil {
		t.Fatal(e)
	}
	start := func() (*wire, *wire, func()) {
		s, e := daemon.New(daemon.Config{Token: "secret", Cwd: cwd, StateDir: store, Backends: reg, NoPlanUsage: true})
		if e != nil {
			t.Fatal(e)
		}
		srv := httptest.NewServer(s.LocalHandler())
		f := fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
		a, b := f.connect(t), f.connect(t)
		for _, w := range []*wire{a, b} {
			w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
		}
		return a, b, func() {
			a.c.CloseNow()
			b.c.CloseNow()
			if e := s.Close(); e != nil {
				t.Error(e)
			}
			srv.Close()
		}
	}
	a, b, stop := start()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	var models proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, nil, &models)
	r := models.Routes[0].RouteID
	var opened proto.SessionOpened
	a.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: cwd, CreationID: "create", RouteID: r}, &opened)
	h := opened.Session
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	fk.Plan("uncertain", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release}})
	v := proto.SubmitParams{Session: h.Session, RouteID: r, ExpectedSelectionVersion: &h.SelectionVersion, OperationID: "uncertain", Intent: "next", Text: "must not repeat"}
	a.send(proto.MethodSessionSubmit, v)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("fake never accepted")
	}
	v.OperationID = "unsent"
	var op proto.OperationStatus
	b.call(proto.MethodSessionSubmit, v, &op)
	if op.State != "queued" {
		t.Fatal(op)
	}
	b.call(proto.MethodSessionAbort, proto.SessionRef{Session: h.Session}, nil)
	if fk.Counts().Stops != 1 {
		t.Fatal("abort waited for prompt ACK")
	}
	stop()
	stop = nil
	a, _, stop = start()
	for id, state := range map[string]string{"uncertain": "unknown", "unsent": "interrupted_unsent", "create": "bound"} {
		op = proto.OperationStatus{}
		a.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: id}, &op)
		if op.State != state || op.LogicalID != h.LogicalID {
			t.Fatal(id, op)
		}
	}
	if count := fk.Counts(); count.NativeSends != 1 || count.AcceptedTurns != 1 || count.Writers != 0 {
		t.Fatal(count)
	}
}

type captureRouteFake struct {
	*drivertest.Fake
	opened chan driver.Binding
}

func (f *captureRouteFake) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, e := f.Fake.Open(ctx, req)
	if e == nil {
		f.opened <- b
	}
	return b, e
}
func TestMultiBackendRouteOperationsWire(t *testing.T) {
	cwd := t.TempDir()
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "store", Models: []driver.Model{{Provider: "p", ID: "a"}, {Provider: "p", ID: "b"}}})
	capture := &captureRouteFake{fake, make(chan driver.Binding, 1)}
	reg, err := driver.NewRegistry(driver.Instance{ID: "local", Kind: "fake", Driver: capture, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true, FollowUp: true, SetModel: true}})
	if err != nil {
		t.Fatal(err)
	}
	s, err := daemon.New(daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", Backends: reg, NoPlanUsage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	srv := httptest.NewServer(s.LocalHandler())
	defer srv.Close()
	f := fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
	a, b := f.connect(t), f.connect(t)
	defer a.c.CloseNow()
	defer b.c.CloseNow()
	for _, w := range []*wire{a, b} {
		w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
	}
	var preview proto.ModelsPreviewResult
	a.call("models.preview", map[string]any{"cwd": cwd}, &preview)
	if len(preview.Routes) != 2 {
		t.Fatal(preview)
	}
	r := preview.Routes[0].RouteID
	var opened proto.SessionOpened
	a.call("session.new", map[string]any{"creationId": "create-direct", "routeId": r, "cwd": cwd}, &opened)
	h := opened.Session.Session
	meta := a.snapshot(h).Meta
	if h == "" || meta.LogicalID == "" || meta.SelectedRoute != r || meta.File != "" {
		t.Fatal(meta)
	}
	v := meta.SelectionVersion
	before := fake.Counts()
	for i := range 100 {
		r = preview.Routes[i%2].RouteID
		var got struct {
			SelectionVersion uint64 `json:"selectionVersion"`
		}
		a.call("session.selectRoute", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": v}, &got)
		v = got.SelectionVersion
	}
	if after := fake.Counts(); after.Opened != before.Opened || after.NativeSends != before.NativeSends {
		t.Fatal(before, after)
	}
	b.fails(proto.CodeUnavailable, "session.selectRoute", map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": v - 1})
	sub := map[string]any{"session": h, "routeId": r, "expectedSelectionVersion": v, "intent": "next", "text": "once", "operationId": "op-a"}
	var op proto.OperationStatus
	a.call("session.submit", sub, &op)
	b.call("session.submit", sub, &op)
	if op.State != "accepted" || len(fake.Dispatches()) != 1 {
		t.Fatal(op, fake.Dispatches())
	}
	sub["operationId"] = "op-b"
	a.call("session.submit", sub, &op)
	if op.State != "queued" || len(fake.Dispatches()) != 1 {
		t.Fatal(op)
	}
	b.call("session.cancelPending", map[string]any{"session": h, "operationId": "op-b"}, &op)
	if op.State != "cancelled" {
		t.Fatal(op)
	}
	b.call("operations.get", map[string]string{"operationId": "op-a"}, &op)
	if op.State != "accepted" {
		t.Fatal(op)
	}
	// Stale and conflicting input has no native dispatch. Another ID carrying
	// exactly the same text is independent, including a busy native steer.
	sub["operationId"] = "stale"
	sub["expectedSelectionVersion"] = v - 1
	b.fails(proto.CodeUnavailable, "session.submit", sub)
	sub["expectedSelectionVersion"] = v
	sub["operationId"] = "op-a"
	sub["text"] = "changed"
	b.fails(proto.CodeConflict, "session.submit", sub)
	if len(fake.Dispatches()) != 1 {
		t.Fatal(fake.Dispatches())
	}
	sub["text"] = "once"
	sub["operationId"] = "steer"
	sub["intent"] = "steer"
	b.call("session.submit", sub, &op)
	if op.State != "accepted" || fake.Dispatches()[1].Intent != "steer" {
		t.Fatal(op)
	}
	// Both clients CAS the same version. Exactly one update is committed.
	pick := map[string]any{"session": h, "routeId": preview.Routes[0].RouteID, "expectedSelectionVersion": v}
	aID, bID := a.send("session.selectRoute", pick), b.send("session.selectRoute", pick)
	ea, eb := a.wait(aID, nil), b.wait(bID, nil)
	if (ea == nil) == (eb == nil) || ea != nil && ea.Reason != "selection_conflict" || eb != nil && eb.Reason != "selection_conflict" {
		t.Fatal(ea, eb)
	}
	v++
	sub["routeId"] = preview.Routes[0].RouteID
	sub["operationId"] = "frozen"
	sub["expectedSelectionVersion"] = v
	b.fails(proto.CodeUnavailable, "session.submit", sub)
	sub["intent"] = "next"
	b.call("session.submit", sub, &op)
	if op.State != "queued" {
		t.Fatal(op)
	}
	pick["expectedSelectionVersion"] = v
	pick["routeId"] = r
	a.call("session.selectRoute", pick, nil)
	binding := <-capture.opened
	for _, turn := range []string{"turn-1", "turn-2"} {
		if err := fake.Emit(binding, driver.Event{Kind: driver.TurnEnded, TurnID: turn}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for op.State != "accepted" {
		if time.Now().After(deadline) {
			t.Fatal("queued turn did not dispatch", op)
		}
		b.call("operations.get", map[string]string{"operationId": "frozen"}, &op)
		if op.State != "queued" && op.State != "send_attempting" && op.State != "accepted" {
			t.Fatal(op)
		}
	}
	if calls := fake.Dispatches(); len(calls) != 3 || calls[2].Model != preview.Routes[0].Model || calls[2].Intent != "next" {
		t.Fatal(calls)
	}
}
