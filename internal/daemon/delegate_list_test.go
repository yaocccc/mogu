package daemon

import (
	"context"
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
}

func (*delegateReader) Namespace() string { return "test" }
func (d *delegateReader) ReadProjectedSpan(context.Context, driver.NativeKey, driver.Span, session.SnapshotPreparation) (session.ProjectedSpan, error) {
	return session.ProjectedSpan{Model: session.ModelInfo{ID: d.model}, Items: d.items, ItemEntries: make([]string, len(d.items)), History: driver.History{Fingerprint: "stable"}}, nil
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
	require.NoError(t, idx.Hide(ctx, child.ID, true))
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
	s := &Server{ctx: ctx, index: idx, backends: reg}
	for _, want := range []string{"result", ""} {
		list, err := s.listSubagents(ctx, parent.ID)
		require.That(t, err == nil && len(list.Subagents) == 1, list, err)
		row := list.Subagents[0]
		require.That(t, row.LogicalID == child.ID && row.Title == "review" && row.Model == "model" && row.Status == proto.StatusIdle && row.Backend == "main", row)
		last := row.LastDispatch
		require.That(t, last != nil && last.OperationID == "dispatch" && last.State == "completed" && last.Summary == want, last)
		d.items[0].Role = "user"
	}
	d.model = ""
	cold, err := s.listSubagents(ctx, parent.ID)
	require.That(t, err == nil && len(cold.Subagents) == 1 && cold.Subagents[0].Model == "", cold, err)
	h := newHandle(s, "", child.CWD)
	h.listed.Status = proto.StatusWorking
	h.state.Items = []session.Item{{Role: "assistant", Text: "result"}}
	s.byLogical = map[string]*handle{child.ID: h}
	d.model = "cold-model"
	for _, tc := range []struct{ live, want string }{{"live-model", "live-model"}, {"", "cold-model"}} {
		h.state.Model.ID = tc.live
		go func() {
			select {
			case job := <-h.jobs:
				job()
			case <-ctx.Done():
			}
		}()
		list, err := s.listSubagents(ctx, parent.ID)
		require.That(t, err == nil && len(list.Subagents) == 1, list, err)
		row := list.Subagents[0]
		require.That(t, row.Status == proto.StatusWorking && row.Model == tc.want && row.LastDispatch != nil && row.LastDispatch.Summary == "result", row)
	}
}

func TestDelegateSummary(t *testing.T) {
	require.That(t, delegateSummary("unsafe\x1b[31m") == "", "control text disclosed")
	exact := strings.Repeat("a", 2048)
	require.That(t, delegateSummary(exact) == exact, "clipped a complete summary")
	got := delegateSummary(strings.Repeat("界", 900))
	require.That(t, utf8.ValidString(got) && len(got) <= 2048 && strings.HasPrefix(got, "界"), len(got))
}
