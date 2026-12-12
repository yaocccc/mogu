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
	"github.com/yaocccc/mogu/internal/view"
)

// Initial and Final are independent session.subscribe replies. Nothing here
// generates patches from a diff: Patches are the observer's actual WS events.
type clientTrace struct {
	Initial proto.Snapshot `json:"initial"`
	Patches []proto.Patch  `json:"patches"`
	Final   proto.Snapshot `json:"final"`
}

func checkClientTrace(t *testing.T, tr clientTrace) {
	t.Helper()
	clone := func() proto.Snapshot {
		var s proto.Snapshot
		if err := json.Unmarshal([]byte(stringify(tr.Initial)), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := clone()
	gap := len(tr.Patches) / 2
	if len(tr.Patches) < 4 || tr.Final.Meta.BindingEpoch <= s.Meta.BindingEpoch || tr.Final.Meta.Source == s.Meta.Source {
		t.Fatal("trace has no binding transition")
	}
	rich := false
	for i, p := range tr.Patches {
		if p.Session != s.Meta.Session {
			t.Fatal("patch for another session")
		}
		if i == gap {
			before := stringify(s)
			if err := s.Apply(tr.Patches[i+1]); !errors.Is(err, proto.ErrResync) || stringify(s) != before {
				t.Fatal("gap mutated the snapshot or didn't request resync")
			}
		}
		if err := s.Apply(p); err != nil {
			t.Fatal(err)
		}
		if p.Items != nil {
			rich = rich || slices.ContainsFunc(p.Items.Items, func(it view.Item) bool { return it.Role == "tool" && it.HasResult && it.Source == "cx" })
		}
	}
	if !rich || stringify(s) != stringify(tr.Final) {
		t.Fatalf("rich patch=%v, replay equals independent final=%v", rich, stringify(s) == stringify(tr.Final))
	}
}

func TestMultiBackendClientTrace(t *testing.T) {
	e := queueEdgeFixture(t)
	w := e.w
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}})
	var o proto.SessionOpened
	w.call("session.new", map[string]string{"cwd": e.root, "routeId": e.pi, "creationId": "trace-create"}, &o)
	h := o.Session.Session
	v := w.snapshot(h).Meta.SelectionVersion
	e.submit(h, e.pi, "trace-a", "first task\n"+strings.Repeat("line for the reading anchor. ", 80), v, "accepted")
	e.await(t, "trace-a", "completed")
	v = e.pick(h, e.cx, v)
	e.submit(h, e.cx, "trace-b", "second task", v, "accepted")
	s := w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && slices.ContainsFunc(s.Items, func(i view.Item) bool { return i.Text == "second task" && i.Source == "cx" })
	})
	observer := recoveryPeer(t, e.fixture)
	tr := clientTrace{Initial: observer.snapshot(h)}
	observer.events = nil
	edgeAnswer(w, h, s.Meta.Dialogs[0])
	e.await(t, "trace-b", "completed")
	v = e.pick(h, e.pi, v)
	e.submit(h, e.pi, "trace-c", "third task", v, "accepted")
	e.await(t, "trace-c", "completed")
	w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && slices.ContainsFunc(s.Items, func(it view.Item) bool { return it.Source == "pi" && it.Text == "third task" }) && len(s.Items) > 0 && s.Items[len(s.Items)-1].Role == "assistant"
	})
	tr.Final = observer.snapshot(h)
	for _, ev := range observer.events {
		if ev.Event == proto.EventSessionPatch {
			var p proto.Patch
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				t.Fatal(err)
			}
			tr.Patches = append(tr.Patches, p)
		}
	}
	checkClientTrace(t, tr)
	if os.Getenv("MOGU_EXPORT_CLIENT_TRACE") == "1" {
		// Fixed file in the outer sandbox, never a caller-supplied output path.
		dir := os.Getenv("MOGU_E2E")
		if filepath.Dir(dir) != "/tmp" || !strings.HasPrefix(filepath.Base(dir), "mogu-e2e.") {
			t.Fatal("not a sandbox")
		}
		data := redactClientTrace(t, tr, e.root)
		if err := os.WriteFile(filepath.Join(dir, "client-trace.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// Preserve revision numbers, epoch changes, item indices and all equality
// relations. Only opaque IDs, host locators and timestamps are anonymized.
func redactClientTrace(t *testing.T, tr clientTrace, root string) []byte {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(stringify(tr)), &doc); err != nil {
		t.Fatal(err)
	}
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
				if err != nil {
					t.Fatal(err)
				}
				return time.Unix(0, 0).UTC().Add(v.Sub(tr.Initial.Meta.Working.Started)).Format(time.RFC3339Nano)
			case "session", "logicalId", "segmentId", "nativeId", "id", "toolId", "entryId", "selectedRoute", "activeRoute", "routeId", "file", "nativeReceipt":
				if ids[a] == "" {
					ids[a] = fmt.Sprintf("ref-%03d", len(ids)+1)
				}
				return ids[a]
			}
			return strings.ReplaceAll(a, root, "/fixture")
		case float64:
			switch k {
			case "modified", "created", "timestamp", "startedAt":
				if clocks[a] == 0 {
					clocks[a] = float64(len(clocks) + 1)
				}
				return clocks[a]
			}
		}
		return v
	}
	data, err := json.MarshalIndent(walk("", doc), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{root, "/tmp/", "Historical reference only;", "PRIVATE_REASONING_SENTINEL"} {
		if bytes.Contains(data, []byte(bad)) {
			t.Fatal("unexpected host or native-only data in exported trace")
		}
	}
	var clean clientTrace
	if err = json.Unmarshal(data, &clean); err != nil {
		t.Fatal(err)
	}
	checkClientTrace(t, clean)
	return append(data, '\n')
}

func TestMultiBackendRecordedClientTrace(t *testing.T) {
	b, err := os.ReadFile("../../tests/multi-backend/trace/mixed.json")
	if err != nil {
		t.Fatal(err)
	}
	var tr clientTrace
	if err = json.Unmarshal(b, &tr); err != nil {
		t.Fatal(err)
	}
	checkClientTrace(t, tr)
}
