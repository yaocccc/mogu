//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Pause once after releasing the source, before a real delayed-header target.
type r5Target struct {
	*pi.Driver
	once             sync.Once
	entered, proceed chan struct{}
}

func (d *r5Target) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	d.once.Do(func() {
		close(d.entered)
		select {
		case <-d.proceed:
		case <-ctx.Done():
		}
	})
	return d.Driver.Open(ctx, r)
}

func TestR5NativeMetadataHandoff(t *testing.T) {
	for _, mode := range []string{"live", "close_flush", "divergent_flush"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				require.NoError(t, err)
			}
			dst := &r5Target{entered: make(chan struct{}), proceed: make(chan struct{})}
			var src *pi.Driver
			f := setupWith(t, "testdata/handoff_pi.py", func(c *daemon.Config) {
				*c = daemon.LegacyTransfers(*c)
				c.NoPlanUsage = true
				c.StateDir = c.Cwd + "/state"
				targetDir := c.Cwd + "/other-pi"
				for _, dir := range []string{c.AgentDir, targetDir} {
					must(os.MkdirAll(dir, 0700))
					writeJSON(t, filepath.Join(dir, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model", "contextWindow": 65536}}}}})
				}
				var err error
				src, err = pi.New(pi.Config{Bin: c.Pi, AgentDir: c.AgentDir})
				must(err)
				dst.Driver, err = pi.New(pi.Config{Bin: c.Pi, AgentDir: targetDir, Args: []string{"--fixture-reserved"}})
				must(err)
				c.Backends, err = driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: src, Health: driver.Ready, Capabilities: driver.Capabilities{SetModel: true}}, driver.Instance{ID: "other", Kind: "pi", Driver: dst, Health: driver.Ready, Capabilities: driver.Capabilities{SetModel: true}})
				must(err)
			})
			unblock := sync.OnceFunc(func() { close(dst.proceed) })
			defer unblock()
			w := f.connect(t)
			w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1", "modelRoutesV1"}}, nil)
			var pv proto.ModelsPreviewResult
			w.call("models.preview", map[string]string{"cwd": f.root}, &pv)
			routes := map[string]string{}
			for _, r := range pv.Routes {
				if r.Model == "fixture-model" {
					routes[r.BackendID] = r.RouteID
				}
			}
			var opened proto.SessionOpened
			w.call("session.new", map[string]string{"creationId": "initial", "cwd": f.root, "routeId": routes["pi"]}, &opened)
			handle := opened.Session.Session
			meta := w.snapshot(handle).Meta
			v := meta.SelectionVersion
			params := func(op, route, body string) map[string]any {
				return map[string]any{"session": handle, "operationId": op, "intent": "next", "text": body, "routeId": routes[route], "expectedSelectionVersion": v}
			}
			var op proto.OperationStatus
			poll := func(id string) {
				waitFor(t, 5*time.Second, id, func() bool {
					w.call("operations.get", map[string]string{"operationId": id}, &op)
					return op.State == "completed"
				})
			}
			const pw = "samplePW42"
			const ordinary = "git push -u https://example.test/repo main"
			const body = "curl -su one:" + pw + " -sSu one:" + pw + " -Lu one:" + pw + " -suone:" + pw + " example.test\n" + ordinary
			w.call("session.submit", params("source", "pi", body), &op)
			poll("source")
			meta = w.snapshot(handle).Meta
			idx, err := catalog.Open(f.root + "/state")
			must(err)
			defer idx.Close()
			m, err := idx.CurrentMember(ctx, meta.LogicalID)
			must(err)
			must(idx.Claim(ctx, meta.LogicalID, m.Instance, driver.Metadata{Key: m.Key, CWD: f.root}))
			seg, err := idx.OpenSegment(ctx, meta.LogicalID)
			must(err)
			history, err := src.ReadHistory(ctx, seg.Key, driver.Span{})
			must(err)
			// Legacy Pi may not yet have needed an indexed checkpoint.
			if seg.Tail.Cursor == "" {
				must(idx.Checkpoint(ctx, seg, catalog.Boundary{Cursor: history.Through, Fingerprint: history.Fingerprint, Branch: seg.Tail.Branch}, uint64(len(history.Records))))
				seg, err = idx.OpenSegment(ctx, meta.LogicalID)
				must(err)
			}
			require.That(t, seg.Tail.Cursor == history.Through && seg.SeqEnd == uint64(len(history.Records)), "missing source checkpoint", seg)
			var retired driver.NativeKey
			if mode == "live" {
				w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: opened.Session.File, Name: "live metadata"}, nil)
				suffix, err := src.ReadHistory(ctx, seg.Key, driver.Span{After: seg.Tail.Cursor})
				must(err)
				old, err := idx.OpenSegment(ctx, meta.LogicalID)
				must(err)
				if starts(t, f.root) != 1 || w.snapshot(handle).Meta.Phase != proto.PhaseLive || old != seg || suffix.Through == seg.Tail.Cursor || len(suffix.Records) != 0 {
					t.Fatal("expected live writer with metadata beyond the durable checkpoint")
				}
				unblock()
			}
			var sel proto.SelectionResult
			w.call("session.selectRoute", map[string]any{"session": handle, "routeId": routes["other"], "expectedSelectionVersion": v}, &sel)
			v = sel.SelectionVersion
			p := params("first", "other", "continue")
			req := w.send("session.submit", p)
			if mode != "live" {
				select {
				case <-dst.entered:
				case <-time.After(5 * time.Second):
					t.Fatal("target not opened")
				}
				file, err := os.OpenFile(opened.Session.File, os.O_WRONLY|os.O_APPEND, 0)
				must(err)
				var parent any = history.Through
				if mode == "divergent_flush" {
					parent = nil
				}
				must(json.NewEncoder(file).Encode(map[string]any{"type": "session_info", "name": "late", "id": "late-info", "parentId": parent}))
				must(file.Close())
				unblock()
			}
			if e := w.wait(req, &op); e != nil {
				t.Fatal(e)
			}
			id := "first"
			if mode != "live" {
				require.That(t, op.State == "failed" && op.Reason == "source_tail_unverified", op)
				files, err := filepath.Glob(f.root + "/other-pi/sessions/*/*.jsonl")
				must(err)
				require.Thatf(t, len(files) == 1, "expected one claimed inode, got %d", len(files))
				st, err := os.Stat(files[0])
				must(err)
				require.That(t, st.Size() == 0, "unexpected header or send")
				ms, err := idx.Members(ctx, meta.LogicalID)
				must(err)
				require.That(t, len(ms) == 2, ms)
				for _, m := range ms {
					if m.Instance == "other" {
						retired = m.Key
						state, err := idx.CandidateState(ctx, meta.LogicalID, m.Key)
						must(err)
						require.That(t, state == "retired", state)
					}
				}
				ts, err := idx.Transfers(ctx, meta.LogicalID)
				must(err)
				require.That(t, len(ts) == 0, "unexpected permit")
				w.call("session.submit", p, &op)
				require.That(t, retired.ID != "" && op.State == "failed", "missing retired target or replay not fenced", op)
				id = "retry"
				w.call("session.submit", params(id, "other", "continue"), &op)
				if mode == "divergent_flush" {
					require.That(t, op.State == "failed", "unproven ancestry", op)
					ts, err = idx.Transfers(ctx, meta.LogicalID)
					must(err)
					require.That(t, len(ts) == 0, "divergent branch dispatched")
					return
				}
			}
			require.That(t, op.State == "accepted", op)
			poll(id)
			segments, err := idx.Segments(ctx, meta.LogicalID)
			must(err)
			if len(segments) != 2 || segments[0].SeqEnd != seg.SeqEnd || segments[0].Tail.Cursor == seg.Tail.Cursor || segments[0].Tail.Fingerprint == seg.Tail.Fingerprint || segments[1].SeqStart != seg.SeqEnd {
				t.Fatal("incorrect native-only progress", segments)
			}
			ts, err := idx.Transfers(ctx, meta.LogicalID)
			must(err)
			require.That(t, len(ts) == 1 && ts[0].OperationID == id && ts[0].State == "verified" && ts[0].Target != retired, "unexpected permit", ts)
			target, err := dst.ReadHistory(ctx, ts[0].Target, driver.Span{})
			must(err)
			require.That(t, len(target.Records) == 2, "duplicate or missing target prompt")
			prompt := target.Records[0].Text
			if strings.Contains(prompt, pw) || strings.Count(prompt, "[redacted]") != 4 || !strings.Contains(prompt, ordinary) || !strings.HasSuffix(prompt, "continue") {
				t.Fatal("unsafe or incomplete native target prompt")
			}
		})
	}
}
