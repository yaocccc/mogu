package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type delegateReader struct {
	driver.Driver // Opening a writer would panic.
	model         string
	items         []session.Item
	reads         int
}

func (*delegateReader) Namespace() string { return "test" }
func (*delegateReader) Models(context.Context, string) ([]driver.RouteModel, error) {
	return nil, nil // No match for the opaque route; never display it as a model.
}
func (d *delegateReader) ReadProjectedSpan(context.Context, driver.NativeKey, driver.Span, session.SnapshotPreparation) (session.ProjectedSpan, error) {
	d.reads++
	return session.ProjectedSpan{Name: "older native title", Model: session.ModelInfo{ID: d.model}, Items: d.items, ItemEntries: make([]string, len(d.items)), History: driver.History{Fingerprint: "stable"}}, nil
}

func TestDelegateMembershipReservation(t *testing.T) {
	s := &Server{}
	// Both creations can overlap, even if another operation is opening the parent.
	open, err := s.reserveLogicalOpen(t.Context(), "parent")
	require.NoError(t, err)
	defer open()
	first := s.reserveDelegation("parent", false)
	require.That(t, first != nil, "unrelated open blocked creation")
	second := s.reserveDelegation("parent", false)
	require.That(t, second != nil, "parallel creation refused")
	first()
	require.That(t, s.reserveDelegation("parent", true) == nil, "delete raced remaining creation")
	second()
	remove := s.reserveDelegation("parent", true)
	require.That(t, remove != nil, "last creation did not release parent")
	require.That(t, s.reserveDelegation("parent", false) == nil, "child added during deletion")
	other := s.reserveDelegation("other", false)
	require.That(t, other != nil, "unrelated parent blocked")
	other()
	remove()
	again := s.reserveDelegation("parent", false)
	require.That(t, again != nil, "delete did not release parent")
	again()
}

func TestDelegateLookupCanceled(t *testing.T) {
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	s := &Server{index: idx}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = s.createSubagent(ctx, "parent", delegateProfiles{"worker": {}}, createAgent{Profile: "worker", Title: "Task", Prompt: "check"})
	require.That(t, errors.Is(err, context.Canceled), "create", err)
	_, err = s.messageChild(ctx, "parent", agentMessage{To: "child", Message: "check"})
	require.That(t, errors.Is(err, context.Canceled), "send", err)
	_, err = s.archiveSubagent(ctx, "parent", agentDispatch{LogicalID: "child", OperationID: "op"})
	require.That(t, errors.Is(err, context.Canceled), "archive", err)
}

func TestDelegateListCold(t *testing.T) {
	ctx := t.Context()
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	parent, _, err := idx.Observe(ctx, "main", driver.Metadata{Key: driver.NativeKey{Kind: "fake", Namespace: "test", ID: "p"}, CWD: "/project"})
	require.NoError(t, err)
	child, err := idx.BeginCreate(ctx, catalog.Intent{OperationID: "child", Instance: "main", Kind: "fake", Namespace: "test", CWD: "/project", DelegatedBy: parent.ID, Name: "review"})
	require.NoError(t, err)
	_, err = idx.CommitCreate(ctx, "child", "main", driver.Metadata{Key: driver.NativeKey{Kind: "fake", Namespace: "test", ID: "c"}, CWD: "/project"})
	require.NoError(t, err)
	for _, id := range []string{"dispatch", "user", "rejected"} {
		_, _, err := idx.RegisterOperation(ctx, catalog.Operation{ID: id, LogicalID: child.ID, Delegated: id == "dispatch", Intent: "next", Route: id}, []byte(id))
		require.NoError(t, err)
		if id == "rejected" {
			_, err = idx.AdvanceOperation(ctx, id, "registered", "failed", "", "busy")
			require.NoError(t, err)
			continue
		}
		from := "registered"
		for _, to := range []string{"send_attempting", "accepted", "completed"} {
			_, err = idx.AdvanceOperation(ctx, id, from, to, "", "")
			require.NoError(t, err)
			from = to
		}
	}
	require.NoError(t, idx.SetResultDigest(ctx, "dispatch", idx.Digest([]byte("result"))))
	applied, _, err := idx.LastSubmitSettings(ctx, child.ID)
	require.That(t, err == nil && applied == "user", applied, err)
	d := &delegateReader{model: "model", items: []session.Item{{Role: "assistant", Text: "result"}, {Role: "assistant", Text: "unrelated"}}}
	reg, err := driver.NewRegistry(driver.Instance{ID: "main", Kind: "fake", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s := &Server{ctx: ctx, index: idx, backends: reg, scanner: catalog.NewScanner(reg, idx, nil)}
	require.NoError(t, idx.Hide(ctx, child.ID, true))
	// Both default orchestration views skip cold archives before reading history.
	active, err := s.listSubagents(ctx, parent.ID, agentList{})
	require.That(t, err == nil && len(active.Subagents) == 0 && d.reads == 0, active, err, d.reads)
	filtered, err := s.logicalList(ctx, proto.SessionsListParams{DelegatedBy: parent.ID, OmitArchived: true})
	require.That(t, err == nil && filtered.Total == 0 && len(filtered.Sessions) == 0 && d.reads == 0, filtered, err, d.reads)
	_, err = s.logicalList(ctx, proto.SessionsListParams{OmitArchived: true})
	require.That(t, err != nil, "omitArchived without a parent")
	// The unfiltered RPC includes archived children but never reads history,
	// even when the model-facing list would need the final answer.
	page, err := s.logicalList(ctx, proto.SessionsListParams{DelegatedBy: parent.ID})
	require.That(t, err == nil && page.Total == 1 && d.reads == 0, page, err, d.reads)
	item := page.Sessions[0]
	require.That(t, item.LogicalID == child.ID && item.IndexName == "review" && item.Title == "review" && item.LastDispatch == "completed", item)
	compact, err := s.listSubagents(ctx, parent.ID, agentList{LogicalID: &child.ID, Compact: new(true)})
	require.That(t, err == nil && len(compact.Subagents) == 0 && d.reads == 0, compact, err, d.reads)
	compact, err = s.listSubagents(ctx, parent.ID, agentList{LogicalID: &child.ID, Compact: new(true), IncludeArchived: new(true)})
	require.That(t, err == nil && len(compact.Subagents) == 1 && d.reads == 0, compact, err, d.reads)
	archived := compact.Subagents[0]
	require.That(t, archived.Archived && archived.Title == "review" && archived.Model == "" && archived.LastDispatch != nil &&
		archived.LastDispatch.OperationID == "dispatch" && archived.LastDispatch.Summary == "", archived)
	for _, want := range []string{"result", ""} {
		list, err := s.listSubagents(ctx, parent.ID, agentList{IncludeArchived: new(true)})
		require.That(t, err == nil && len(list.Subagents) == 1, list, err)
		row := list.Subagents[0]
		require.That(t, row.Archived, row)
		require.That(t, row.LogicalID == child.ID && row.Title == "review" && row.Model == "model" && row.Status == proto.StatusIdle && row.Backend == "main", row)
		last := row.LastDispatch
		require.That(t, last != nil && last.OperationID == "dispatch" && last.State == "completed" && last.Summary == want, last)
		require.That(t, !strings.Contains(string(marshal(last)), `"notDelivered"`), last)
		d.items[0].Role = "user"
	}
	d.model = ""
	cold, err := s.listSubagents(ctx, parent.ID, agentList{IncludeArchived: new(true)})
	require.That(t, err == nil && len(cold.Subagents) == 1 && cold.Subagents[0].Model == "", cold, err)
	h := newHandle(s, "", child.CWD)
	h.logicalID, h.delegatedBy = child.ID, parent.ID
	h.state.IndexName = child.Name
	require.That(t, h.applyNativeName("native review") && h.state.IndexName == child.Name)
	h.listed.Status = proto.StatusWorking
	h.state.Items = []session.Item{{Role: "assistant", Text: "result"}}
	s.byLogical = map[string]*handle{child.ID: h}
	d.model = "cold-model"
	h.routes.runModel = proto.ModelRoute{RouteID: "selected", Model: "selected-model"}
	for _, tc := range []struct {
		state, active, overlay, want string
		reads                        int
	}{
		{"live-model", "", "", "live-model", 0},
		{"", "", "", "cold-model", 1},
		{"", "selected", "", "selected-model", 0},
		{"previous", "selected", "effective", "effective", 0},
	} {
		h.state.Model.ID = tc.state
		if tc.overlay != "" {
			h.routes.live.state.Model = &session.ModelInfo{ID: tc.overlay}
		}
		h.routes.active = tc.active
		h.snapshot = proto.Snapshot{Meta: h.meta(), Items: h.state.Items}
		d.reads = 0
		go func() {
			select {
			case job := <-h.jobs:
				job()
			case <-ctx.Done():
			}
		}()
		list, err := s.listSubagents(ctx, parent.ID, agentList{})
		require.That(t, err == nil && len(list.Subagents) == 1, list, err)
		row := list.Subagents[0]
		require.That(t, row.Title == "review" && row.Status == proto.StatusWorking && row.Model == tc.want && row.LastDispatch != nil && row.LastDispatch.Summary == "result", row)
		require.That(t, d.reads == tc.reads, "history reads", d.reads, row)
	}

	s.byLogical = nil
	// An unpublished handle remains discoverable even when its actor stops.
	s.handles = map[string]*handle{h.id: h}
	close(h.done)
	fallback, err := s.listSubagents(ctx, parent.ID, agentList{})
	require.That(t, err == nil && len(fallback.Subagents) == 1, fallback, err)
	row := fallback.Subagents[0]
	require.That(t, row.Status == proto.StatusWorking && row.Model == "cold-model" && row.LastDispatch != nil && row.LastDispatch.Summary == "", row)
	s.handles = nil
	require.NoError(t, idx.Hide(ctx, child.ID, false))
	_, _, err = idx.RegisterOperation(ctx, catalog.Operation{ID: "refused", LogicalID: child.ID, Delegated: true, Intent: "next", Route: "user"}, []byte("refused"))
	require.NoError(t, err)
	require.NoError(t, idx.Hide(ctx, child.ID, true))
	_, err = idx.AdvanceOperation(ctx, "refused", "registered", "failed", "", "busy")
	require.NoError(t, err)
	list, err := s.listSubagents(ctx, parent.ID, agentList{IncludeArchived: new(true)})
	require.That(t, err == nil && len(list.Subagents) == 1, list, err)
	require.That(t, !strings.Contains(string(marshal(list)), `"pending":true`), list)
	last := list.Subagents[0].LastDispatch
	require.That(t, last != nil && last.OperationID == "refused" && last.State == "failed" && last.Reason == "busy", last)
	got := string(marshal(last))
	require.That(t, strings.Contains(got, `"notDelivered":true`), got)

	_, _, err = idx.RegisterOperation(ctx, catalog.Operation{ID: "late", LogicalID: child.ID, Intent: "next", Route: "user"}, []byte("late"))
	require.NoError(t, err)
	for _, state := range []struct{ from, to string }{{"registered", "send_attempting"}, {"send_attempting", "unknown"}, {"unknown", "acknowledged"}} {
		_, err = idx.AdvanceOperation(ctx, "late", state.from, state.to, "", "")
		require.NoError(t, err)
		list, err := s.listSubagents(ctx, parent.ID, agentList{})
		require.That(t, err == nil && len(list.Subagents) == 1 && list.Subagents[0].Archived, state, list, err)
		require.That(t, strings.Contains(string(marshal(list)), `"pending":true`), state, list)
		// A prior result must not label the retained task as settled.
		page, err := s.logicalList(ctx, proto.SessionsListParams{DelegatedBy: parent.ID, OmitArchived: true})
		require.That(t, err == nil && len(page.Sessions) == 1 && page.Sessions[0].LastDispatch == "", state, page, err)
	}
}

type delegateCatalogReader struct {
	delegateReader
	ns    string
	calls map[string]int
}

func (d *delegateCatalogReader) Namespace() string { return d.ns }
func (d *delegateCatalogReader) Models(_ context.Context, cwd string) ([]driver.RouteModel, error) {
	d.calls[cwd]++
	return []driver.RouteModel{{Model: driver.Model{ID: "one"}}, {Model: driver.Model{ID: "two"}}}, nil
}

func TestDelegateListColdCatalog(t *testing.T) {
	ctx := t.Context()
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	parent, _, err := idx.Observe(ctx, "main", driver.Metadata{Key: driver.NativeKey{Kind: "fake", Namespace: "test", ID: "p"}, CWD: "/project"})
	require.NoError(t, err)
	main := &delegateCatalogReader{ns: "test", calls: map[string]int{}}
	other := &delegateCatalogReader{ns: "other", calls: map[string]int{}}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "main", Kind: "fake", Driver: main, Health: driver.Ready},
		driver.Instance{ID: "other", Kind: "fake", Driver: other, Health: driver.Ready},
	)
	require.NoError(t, err)
	s := &Server{ctx: ctx, index: idx, backends: reg}
	want := map[string]string{}
	var target string
	for _, tc := range []struct{ id, instance, cwd, model string }{
		{"a", "main", "/project", "one"},
		{"b", "main", "/project", "two"},
		{"c", "main", "/elsewhere", "one"},
		{"d", "other", "/project", "two"},
	} {
		i, _ := reg.Lookup(tc.instance)
		key := driver.NativeKey{Kind: i.Kind, Namespace: i.Driver.Namespace(), ID: tc.id}
		child, err := idx.BeginCreate(ctx, catalog.Intent{OperationID: tc.id, Instance: tc.instance, Kind: key.Kind, Namespace: key.Namespace, CWD: tc.cwd, DelegatedBy: parent.ID})
		require.NoError(t, err)
		_, err = idx.CommitCreate(ctx, tc.id, tc.instance, driver.Metadata{Key: key, CWD: tc.cwd})
		require.NoError(t, err)
		require.NoError(t, idx.FenceSettings(ctx, child.ID, key))
		require.NoError(t, idx.ConfirmSettings(ctx, child.ID, key, actualRoute(i, "", tc.model), ""))
		want[child.ID] = tc.model
		if tc.id == "d" {
			target = child.ID
		}
	}
	compact, err := s.listSubagents(ctx, parent.ID, agentList{Compact: new(true)})
	require.That(t, err == nil && len(compact.Subagents) == len(want), compact, err)
	require.That(t, main.reads == 0 && other.reads == 0 && len(main.calls) == 0 && len(other.calls) == 0, main, other)
	for call := 1; call <= 2; call++ {
		list, err := s.listSubagents(ctx, parent.ID, agentList{})
		require.That(t, err == nil && len(list.Subagents) == len(want), list, err)
		for _, row := range list.Subagents {
			require.That(t, row.Model == want[row.LogicalID], row)
		}
		require.That(t, main.calls["/project"] == call && main.calls["/elsewhere"] == call && other.calls["/project"] == call, call, main.calls, other.calls)
	}
	one, err := s.listSubagents(ctx, parent.ID, agentList{LogicalID: &target})
	require.That(t, err == nil && len(one.Subagents) == 1 && one.Subagents[0].LogicalID == target && one.Subagents[0].Model == want[target], one, err)
	require.That(t, main.reads == 6 && other.reads == 3 && main.calls["/project"] == 2 && main.calls["/elsewhere"] == 2 && other.calls["/project"] == 3, main, other)
}

func TestDelegateListColdPi(t *testing.T) {
	ctx := t.Context()
	cwd := t.TempDir()
	d, err := newNativePi(t.TempDir(), "unused")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(d.Namespace(), 0700))
	path := filepath.Join(d.Namespace(), "child.jsonl")
	// No model_change entry: only a whole-owner preview sees the assistant model.
	header := marshal(map[string]string{"type": "session", "id": "c", "cwd": cwd})
	require.NoError(t, os.WriteFile(path, append(header, `
{"type":"message","id":"a","message":{"role":"assistant","provider":"p","model":"recorded","content":"answer"}}
{"type":"session_info","id":"n","parentId":"a","name":"Native review"}
`...), 0600))
	st, err := os.Stat(path)
	require.NoError(t, err)
	key, err := d.FileKey(filepath.Base(path), "c", st)
	require.NoError(t, err)
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	parent, _, err := idx.Observe(ctx, "main", driver.Metadata{Key: driver.NativeKey{Kind: "fake", Namespace: "test", ID: "p"}, CWD: cwd})
	require.NoError(t, err)
	_, err = idx.BeginCreate(ctx, catalog.Intent{OperationID: "child", Instance: "pi", Kind: key.Kind, Namespace: key.Namespace, CWD: cwd, DelegatedBy: parent.ID})
	require.NoError(t, err)
	_, err = idx.CommitCreate(ctx, "child", "pi", driver.Metadata{Key: key, CWD: cwd})
	require.NoError(t, err)
	reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: key.Kind, Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s := &Server{ctx: ctx, index: idx, backends: reg}
	list, err := s.listSubagents(ctx, parent.ID, agentList{})
	require.That(t, err == nil && len(list.Subagents) == 1, list, err)
	row := list.Subagents[0]
	require.That(t, row.Title == "Native review" && row.Model == "recorded" && row.LastDispatch == nil, row)
}

func TestDelegateSummary(t *testing.T) {
	require.That(t, delegateText("unsafe\x1b[31m") == "", "control text disclosed")
	exact := strings.Repeat("a", 2048-len("…")) + "…"
	got, cut := delegateSummary(exact)
	require.That(t, got == exact && !cut, "clipped a complete summary")
	long := strings.Repeat("界", 900)
	got, cut = delegateSummary(long)
	require.That(t, cut && utf8.ValidString(got) && len(got) <= 2048 && strings.HasSuffix(got, "…"), len(got))
	require.That(t, delegateReport(long) == long, "report clipped to summary")
	exact = strings.Repeat("a", 8192)
	require.That(t, delegateReport(exact) == exact, "clipped a complete report")
	report := delegateReport(exact + "b")
	require.That(t, len(report) == 8192 && strings.HasSuffix(report, "… [truncated]"), len(report))
}
