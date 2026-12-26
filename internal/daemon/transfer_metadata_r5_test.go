//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A rename advances the live Pi branch without appending a message.
// Handing off to a second Pi instance must still export that branch once.
func TestR5NativeMetadataHandoff(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f, src, dst := setupMetadataHandoff(t)
	w := recoveryPeer(t, f)
	pv := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": f.root})
	routes := map[string]string{"pi": routeIDFor(pv, "pi", "fixture-model"), "other": routeIDFor(pv, "other", "fixture-model")}
	opened := callResult[proto.SessionOpened](w, "session.new", map[string]string{"cwd": f.root, "routeId": routes["pi"]})
	handle := opened.Session.Session
	w.snapshot(handle)
	params := func(op, route, body string) map[string]any {
		return map[string]any{"session": handle, "operationId": op, "intent": "next", "text": body, "routeId": routes[route]}
	}
	var op proto.OperationStatus
	poll := func(id string) {
		w.waitCompleted(t, &op, id, 5*time.Second, id)
	}
	const pw = "samplePW42"
	const ordinary = "git push -u https://example.test/repo main"
	const body = "curl -su one:" + pw + " -sSu one:" + pw + " -Lu one:" + pw + " -suone:" + pw + " example.test\n" + ordinary
	w.call("session.submit", params("source", "pi", body), &op)
	poll("source")
	meta := w.snapshot(handle).Meta
	idx, err := catalog.Open(f.root+"/state", backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	waitNative := func(id string) catalog.NativeRef {
		t.Helper()
		var ref catalog.NativeRef
		waitFor(t, 5*time.Second, "native binding for "+id, func() bool {
			var err error
			ref, err = idx.NativeRef(ctx, id)
			require.NoError(t, err)
			return ref != (catalog.NativeRef{})
		})
		return ref
	}
	m := waitNative(meta.LogicalID)
	history, err := src.ReadHistory(ctx, m.Key, driver.Span{})
	require.NoError(t, err)
	// Simulate the native writer recording a name, not a local Mogu alias.
	rows := edgeRows(t, opened.Session.File)
	file, err := os.OpenFile(opened.Session.File, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = fmt.Fprintf(file, "{\"type\":\"session_info\",\"id\":\"rename\",\"parentId\":%q,\"name\":\"live metadata\"}\n", rows[len(rows)-1]["id"])
	require.NoError(t, err)
	require.NoError(t, file.Close())
	suffix, err := src.ReadHistory(ctx, m.Key, driver.Span{After: history.Through})
	require.NoError(t, err)
	require.That(t, starts(t, f.root) == 1 && w.snapshot(handle).Meta.Phase == proto.PhaseLive &&
		suffix.Through != history.Through && len(suffix.Records) == 0, "expected live metadata beyond the last message")
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: handle, TargetBackend: "other",
	})
	require.That(t, draft.TargetBackend == "other" && draft.Cwd == f.root &&
		!strings.Contains(draft.Text, pw) && strings.Count(draft.Text, "[redacted]") == 4 &&
		strings.Contains(draft.Text, ordinary), draft)
	next := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: draft.Cwd, RouteID: routes["other"],
	}).Session
	w.snapshot(next.Session)
	req := proto.SubmitParams{
		Session: next.Session, OperationID: "first", Intent: "next", Text: draft.Text + "continue",
		RouteID: routes["other"],
	}
	w.call(proto.MethodSessionSubmit, req, &op)
	require.That(t, op.State == "accepted" && op.LogicalID == next.LogicalID && next.LogicalID != meta.LogicalID, op)
	poll("first")
	require.That(t, callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, req) == op, "replay changed receipt")
	member := waitNative(next.LogicalID)
	require.That(t, member.Instance == "other" && member.Key != m.Key, member)
	target, err := dst.ReadHistory(ctx, member.Key, driver.Span{})
	require.NoError(t, err)
	require.That(t, len(target.Records) == 2, "duplicate or missing target prompt")
	prompt := target.Records[0].Text
	require.That(t, !strings.Contains(prompt, pw) && strings.Count(prompt, "[redacted]") == 4 &&
		strings.Contains(prompt, ordinary) && strings.HasSuffix(prompt, "continue"), "unsafe or incomplete native target prompt")
}
