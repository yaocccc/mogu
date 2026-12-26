//go:build unix

package codex

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestFileChangeDisplay(t *testing.T) {
	t.Parallel()
	s, err := native.NewScope(t.TempDir(), "")
	require.NoError(t, err)
	k, err := s.Key("thread")
	require.NoError(t, err)
	b := binding{src: driver.Source{Epoch: 1, Key: k}, active: "turn", cwd: "/work", events: make(chan driver.Event, 1), items: map[string]streamItem{}, files: map[string]*fileScope{}}
	send := func(method, fields string) driver.Event {
		t.Helper()
		body := `{"threadId":"thread","turnId":"turn",` + fields + `}`
		require.That(t, b.event(rpc.Event{Method: method, Params: json.RawMessage(body)}) && len(b.events) == 1, method)
		e := <-b.events
		require.That(t, e.Kind == driver.ToolUpdated && e.Display != nil && e.Display.ToolName == "fileChange", e)
		return e
	}
	const start = `"item":{"id":"patch","type":"fileChange","status":"inProgress","changes":[{"path":"first.go","diff":"+first","kind":{"type":"add"}}]}`
	const changes = `[{"path":"a","kind":{"type":"update","move_path":"b","other":"private"},"diff":"-old\n+new"},{"path":"c","kind":{"type":"delete"},"diff":"gone","extra":"private"}]`
	v := send("item/started", start)
	require.That(t, !v.Display.Finished && v.Text == "" && bytes.Contains(v.Display.Arguments, []byte("first.go")), v)
	p := send("item/fileChange/patchUpdated", `"itemId":"patch","changes":`+changes)
	require.That(t, !p.Display.Finished && p.ItemID == v.ItemID && bytes.Contains(p.Display.Arguments, []byte(`"move_path":"b"`)) && !bytes.Contains(p.Display.Arguments, []byte("first.go")), p)
	const done = `{"id":"patch","type":"fileChange","status":"completed","changes":` + changes + `}`
	d := send("item/completed", `"item":`+done)
	require.That(t, d.Display.Finished && !d.Display.Failed && bytes.Equal(d.Display.Arguments, p.Display.Arguments) && d.Text == "Completed · 2 files" && !bytes.Contains(d.Display.Arguments, []byte("private")), d)
	const declined = `{"id":"only","type":"fileChange","status":"declined","changes":[{"path":"target","diff":"unapplied","kind":{"type":"private","move_path":"private"}}]}`
	f := send("item/completed", `"item":`+declined)
	require.That(t, f.Display.Finished && f.Display.Failed && f.Text == "Declined · 1 file" && !bytes.Contains(f.Display.Arguments, []byte("private")), f)
	wire := `{"thread":{"id":"thread","sessionId":"s","cwd":"/work","turns":[{"id":"turn","status":"completed","items":[` + done + "," + declined + `]}]}}`
	h, err := native.DecodeRead(t.Context(), s, k, "/work", []byte(wire))
	require.NoError(t, err)
	projection, err := h.Project(driver.Span{})
	require.NoError(t, err)
	for i, ev := range []driver.Event{d, f} {
		item := projection.Items[i]
		require.That(t, item.ID == ev.ItemID && item.HasResult && item.Error == ev.Display.Failed && item.Text == ev.Text && bytes.Equal(item.Details, ev.Display.Details) && bytes.Equal(item.Arguments, ev.Display.Arguments), item)
		require.That(t, projection.History.Records[i].Text == "", "file changes must stay out of handoff text")
	}
	// Legacy text deltas do not erase paths or get replaced by the fallback.
	send("item/started", strings.Replace(start, "patch", "legacy", 1))
	out := send("item/fileChange/outputDelta", `"itemId":"legacy","delta":"real output"`)
	require.That(t, out.Text == "real output" && bytes.Equal(out.Display.Arguments, v.Display.Arguments), out)
	last := send("item/completed", strings.NewReplacer("patch", "legacy", "inProgress", "failed").Replace(start))
	require.That(t, last.Text == "real output" && last.Display.Failed && !bytes.Contains(last.Display.Details, []byte("summary")), last)
	big := send("item/started", strings.NewReplacer("patch", "large", "+first", strings.Repeat("+", 300<<10)).Replace(start))
	require.That(t, string(big.Display.Arguments) == "[]" && bytes.Contains(big.Display.Details, []byte("deferred")), "oversized patch should wait for history")
	b.streamBytes = 2 << 20
	bounded := send("item/started", strings.Replace(start, "patch", "later", 1))
	require.That(t, string(bounded.Display.Arguments) == "[]" && bytes.Contains(bounded.Display.Details, []byte("deferred")), "cumulative patch budget")
	future := strings.Replace(wire, `"kind":{"type":"update","move_path":"b","other":"private"}`, `"kind":"private"`, 1)
	h, err = native.DecodeRead(t.Context(), s, k, "/work", []byte(future))
	require.NoError(t, err)
	projection, err = h.Project(driver.Span{})
	require.NoError(t, err)
	args := string(projection.Items[0].Arguments)
	require.That(t, strings.Contains(args, "+new") && !strings.Contains(args, "private"), "unknown change kind must preserve the patch only")
}
