//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Initial and Final are independent session.subscribe replies. Nothing here
// generates patches from a diff: Patches are the observer's actual WS events.
type clientTrace struct {
	Initial proto.Snapshot `json:"initial"`
	Patches []proto.Patch  `json:"patches"`
	Final   proto.Snapshot `json:"final"`
}

func decodedWireEvents[T any](t testing.TB, frames []proto.Frame, event string) []T {
	t.Helper()
	var out []T
	for _, f := range frames {
		if f.Event == event {
			var v T
			require.NoError(t, json.Unmarshal(f.Data, &v))
			out = append(out, v)
		}
	}
	return out
}

func checkClientTrace(t *testing.T, tr clientTrace) {
	t.Helper()
	var s proto.Snapshot
	require.NoError(t, json.Unmarshal([]byte(stringify(tr.Initial)), &s))
	gap := len(tr.Patches) / 2
	require.That(t, s.Meta.Source == "cx" && s.Meta.LogicalID != "" && s.Meta.NativeID != "", "missing native target")
	require.That(t, len(tr.Patches) >= 4 && tr.Final.Meta.BindingEpoch > s.Meta.BindingEpoch, "trace has no binding transition")
	rich := false
	for i, p := range tr.Patches {
		require.That(t, p.Session == s.Meta.Session, "patch for another session")
		if i == gap {
			before := stringify(s)
			err := s.Apply(tr.Patches[i+1])
			require.That(t, errors.Is(err, proto.ErrResync) && stringify(s) == before, "gap mutated the snapshot or didn't request resync")
		}
		require.NoError(t, s.Apply(p))
		require.That(t, s.Meta.Source == "cx" && s.Meta.Session == tr.Initial.Meta.Session &&
			s.Meta.LogicalID == tr.Initial.Meta.LogicalID && s.Meta.NativeID == tr.Initial.Meta.NativeID, "patch changed the native target")
		if p.Items != nil {
			rich = rich || slices.ContainsFunc(p.Items.Items, func(it view.Item) bool { return it.Role == "tool" && it.HasResult })
		}
	}
	if !rich || stringify(s) != stringify(tr.Final) {
		t.Fatalf("rich patch=%v, replay equals independent final=%v", rich, stringify(s) == stringify(tr.Final))
	}
}

// Capture real patches through a target approval, close and native resume.
func TestMultiBackendClientTrace(t *testing.T) {
	e := queueEdgeFixture(t)
	w := e.w
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	o := callResult[proto.SessionOpened](w, "session.new", map[string]string{"cwd": e.root, "routeId": e.pi, "creationId": "trace-create"})
	h := o.Session.Session
	v := w.snapshot(h).Meta.SelectionVersion
	e.submit(h, e.pi, "trace-a", "first task\n"+strings.Repeat("line for the reading anchor. ", 80), v, "accepted")
	e.await(t, "trace-a", "completed")
	e.await(t, "trace-create", "bound")
	draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{
		Session: h, TargetBackend: "cx",
	})
	o2 := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd: draft.Cwd, RouteID: e.cx, CreationID: "trace-handoff",
	})
	h, v = o2.Session.Session, w.snapshot(o2.Session.Session).Meta.SelectionVersion
	e.submit(h, e.cx, "trace-b", draft.Text+"second task", v, "accepted")
	s := w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && slices.ContainsFunc(s.Items, func(i view.Item) bool {
			return strings.HasSuffix(i.Text, "second task") && strings.Contains(i.Text, "first task")
		})
	})
	observer := recoveryPeer(t, e.fixture)
	tr := clientTrace{Initial: observer.snapshot(h)}
	observer.events = nil
	edgeAnswer(w, h, s.Meta.Dialogs[0])
	e.await(t, "trace-b", "completed")
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
	e.submit(h, e.cx, "trace-c", "third task", v, "accepted")
	e.await(t, "trace-c", "completed")
	w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && slices.ContainsFunc(s.Items, func(it view.Item) bool { return s.Meta.Source == "cx" && it.Text == "third task" }) && len(s.Items) > 0 && s.Items[len(s.Items)-1].Role == "assistant"
	})
	tr.Final = observer.snapshot(h)
	tr.Patches = decodedWireEvents[proto.Patch](t, observer.events, proto.EventSessionPatch)
	checkClientTrace(t, tr)
	if os.Getenv("MOGU_EXPORT_CLIENT_TRACE") == "1" {
		// Fixed file in the outer sandbox, never a caller-supplied output path.
		dir := os.Getenv("MOGU_E2E")
		require.That(t, filepath.Dir(dir) == "/tmp" && strings.HasPrefix(filepath.Base(dir), "mogu-e2e."), "not a sandbox")
		data := redactClientTrace(t, tr, e.root)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "client-trace.json"), data, 0600))
	}
}

// Preserve revision numbers, epoch changes, item indices and all equality
// relations. Only opaque IDs, host locators and timestamps are anonymized.
func redactClientTrace(t *testing.T, tr clientTrace, root string) []byte {
	t.Helper()
	var doc any
	require.NoError(t, json.Unmarshal([]byte(stringify(tr)), &doc))
	ids := map[string]string{}
	clocks := map[float64]float64{}
	var walk func(string, any) any
	walk = func(k string, v any) any {
		switch a := v.(type) {
		case []any:
			for i, b := range a {
				a[i] = walk(k, b)
			}
		case map[string]any:
			ks := make([]string, 0, len(a))
			for key := range a {
				ks = append(ks, key)
			}
			slices.Sort(ks)
			for _, key := range ks {
				a[key] = walk(key, a[key])
			}
		case string:
			if a == "" {
				return a
			}
			switch k {
			case "started", "ended":
				v, err := time.Parse(time.RFC3339Nano, a)
				require.NoError(t, err)
				if v.IsZero() {
					return a
				}
				return time.Unix(0, 0).UTC().Add(v.Sub(tr.Initial.Meta.Working.Started)).Format(time.RFC3339Nano)
			case "session", "logicalId", "nativeId", "id", "toolId", "entryId", "selectedRoute", "activeRoute", "routeId", "file", "nativeReceipt", "deleteAll":
				if ids[a] == "" {
					ids[a] = fmt.Sprintf("ref-%03d", len(ids)+1)
				}
				return ids[a]
			}
			return strings.ReplaceAll(a, root, "/fixture")
		case float64:
			switch k {
			case "modified", "created", "timestamp", "startedAt", "workingStartedAt":
				if clocks[a] == 0 {
					clocks[a] = float64(len(clocks) + 1)
				}
				return clocks[a]
			}
		}
		return v
	}
	data, err := json.MarshalIndent(walk("", doc), "", "  ")
	require.NoError(t, err)
	for _, bad := range []string{root, "/tmp/", "Historical reference only;", "PRIVATE_REASONING_SENTINEL"} {
		require.That(t, !bytes.Contains(data, []byte(bad)), "unexpected host or native-only data in exported trace")
	}
	var clean clientTrace
	require.NoError(t, json.Unmarshal(data, &clean))
	checkClientTrace(t, clean)
	return append(data, '\n')
}

func TestMultiBackendRecordedClientTrace(t *testing.T) {
	b, err := os.ReadFile("../../tests/multi-backend/trace/mixed.json")
	require.NoError(t, err)
	var tr clientTrace
	require.NoError(t, json.Unmarshal(b, &tr))
	checkClientTrace(t, tr)
}
