//go:build linux

package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

type countedPi struct {
	*pi.Driver
	scans, opens atomic.Int32
}

func (d *countedPi) ReadProjectedSpans(ctx context.Context, k driver.NativeKey, sp []driver.Span, p session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	d.scans.Add(1)
	return d.Driver.ReadProjectedSpans(ctx, k, sp, p)
}
func (d *countedPi) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	d.opens.Add(1)
	return d.Driver.Open(ctx, r)
}

func TestMultiBackendSegmentTimelineWire(t *testing.T) {
	for _, mode := range []string{"verified", "accepted_only", "digest_mismatch", "missing_message", "renamed", "external"} {
		t.Run(mode, func(t *testing.T) {
			verified := mode != "digest_mismatch" && mode != "missing_message"
			ctx := t.Context()
			work := t.TempDir()
			state := filepath.Join(work, "state")
			agent := filepath.Join(work, "agent")
			dir := filepath.Join(agent, "sessions", "p")
			must := func(e error) {
				t.Helper()
				require.NoError(t, e)
			}
			must(os.MkdirAll(dir, 0700))
			file := filepath.Join(dir, "p.jsonl")
			bin := filepath.Join(work, "never-start-pi")
			d, e := pi.New(pi.Config{AgentDir: agent, Bin: bin})
			must(e)
			pd := &countedPi{Driver: d}
			const prefix = "PRIVATE_HANDOFF_WRAPPER\n"
			var lines strings.Builder
			emit := func(x any) { b, e := json.Marshal(x); must(e); lines.Write(b); lines.WriteByte('\n') }
			emit(map[string]any{"type": "session", "id": "A", "cwd": work})
			last := ""
			body := func(k string, n int) string { return fmt.Sprintf("%s%d", k, n) }
			for i := 1; i <= 13; i++ {
				for _, role := range []string{"user", "assistant"} {
					id := body(role, i)
					text := body("A/"+role, i)
					if i == 11 && role == "user" {
						text = prefix + text
					}
					var content any = text
					if (i == 2 || i == 12) && role == "assistant" {
						content = []map[string]any{{"type": "toolCall", "id": "same-tool", "name": "read", "arguments": map[string]int{"ordinal": i}}}
					}
					if i == 11 && role == "user" {
						content = []map[string]string{{"type": "text", "text": text}, {"type": "image", "mimeType": "image/png", "data": "fixture-image"}}
					}
					emit(map[string]any{"type": "message", "id": id, "parentId": last, "message": map[string]any{"role": role, "content": content}})
					last = id
				}
			}
			must(os.WriteFile(file, []byte(lines.String()), 0600))
			pg, e := pd.Discover(ctx, "")
			must(e)
			require.That(t, len(pg.Entries) == 1, pg)
			a := pg.Entries[0]
			fk := drivertest.New(drivertest.Config{})
			var recs []driver.Record
			last = ""
			for i := 1; i <= 5; i++ {
				for _, role := range []string{"user", "assistant"} {
					id := body(role, i)
					text := body("B/"+role, i)
					if i == 1 && role == "user" {
						text = prefix + text
					}
					recs = append(recs, driver.Record{ID: id, Parent: last, Role: role, Text: text})
					last = id
				}
			}
			b := fk.Seed("B", work, last, recs)
			piID := "pi"
			if mode == "renamed" {
				piID = "pi-renamed"
			}
			reg, e := driver.NewRegistry(driver.Instance{ID: piID, Kind: "pi", Driver: pd, Health: driver.Ready}, driver.Instance{ID: "other", Kind: "fake", Driver: fk, Health: driver.Ready})
			must(e)
			ix, e := catalog.Open(state)
			must(e)
			l, _, e := ix.Observe(ctx, "pi", a)
			must(e)
			must(ix.Claim(ctx, l.ID, "other", driver.Metadata{Key: b, CWD: work}))
			anchor := func(d driver.Driver, k driver.NativeKey, c string) catalog.Boundary {
				h, e := d.ReadHistory(ctx, k, driver.Span{Through: c})
				must(e)
				return catalog.Boundary{Cursor: c, Branch: "main", Fingerprint: h.Fingerprint}
			}
			p10 := anchor(pd, a.Key, "assistant10")
			b5 := anchor(fk, b, "assistant5")
			p13 := anchor(pd, a.Key, "assistant13")
			root := catalog.Boundary{Branch: "main", Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte("[]")))}
			switchTo := func(op string, target driver.NativeKey, tail, start catalog.Boundary, end uint64, msg, input string, verify bool) {
				l, e = ix.SelectRoute(ctx, l.ID, target.ID, "", l.SelectionVersion)
				must(e)
				_, _, e = ix.RegisterOperation(ctx, catalog.Operation{ID: op, LogicalID: l.ID, Intent: "next", Route: l.SelectedRoute, Version: l.SelectionVersion}, []byte(input))
				must(e)
				gs, e := ix.Segments(ctx, l.ID)
				must(e)
				p := catalog.TransferPlan{OperationID: op, Target: target, Source: gs[len(gs)-1], SourceTail: tail, TargetStart: start, SourceEnd: end, Budget: 32768, PrefixBytes: len(prefix), PrefixMAC: [32]byte(ix.Digest([]byte("prefix\x00" + prefix))), InputMAC: [32]byte(ix.Digest([]byte("input\x00" + input)))}
				must(ix.BeginTransfer(ctx, p))
				must(ix.CommitHandoff(ctx, op, target, "receipt"+op, msg))
				if verify {
					must(ix.VerifyTransfer(ctx, op, catalog.Verification{Target: target, Start: start, Receipt: "receipt" + op, MessageID: msg, PrefixBytes: p.PrefixBytes, PrefixMAC: p.PrefixMAC, InputMAC: p.InputMAC}))
					_, e = ix.AdvanceOperation(ctx, op, "accepted", "completed", "", "")
					must(e)
				}
			}
			switchTo("one", b, p10, root, 10, "user1", "B/user1", true)
			input := "A/user11"
			if mode == "digest_mismatch" {
				input = "different verified bytes"
			}
			msg := "user11"
			if mode == "missing_message" {
				msg = ""
			}
			checkpointed := mode != "accepted_only" && msg != ""
			switchTo("two", a.Key, b5, p10, 15, msg, input, checkpointed)
			if checkpointed {
				gs, e := ix.Segments(ctx, l.ID)
				must(e)
				must(ix.Checkpoint(ctx, gs[2], p13, 18))
			}
			if mode == "renamed" {
				_, _, e = ix.Observe(ctx, piID, a)
				must(e)
			}
			if mode == "external" {
				fk.Seed("B", work, "extra", append(recs, driver.Record{ID: "extra", Parent: last, Role: "assistant", Text: "unknown external append"}))
			}
			must(ix.Close())
			nB := fk.HistoryReads(b)
			s, e := daemon.New(daemon.Config{Token: "secret", StateDir: state, Cwd: work, AgentDir: agent, Pi: bin, Backends: reg, NoPlanUsage: true})
			must(e)
			srv := httptest.NewServer(s.LocalHandler())
			defer func() { srv.Close(); must(s.Close()) }()
			f := fixture{s: s, url: "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath}
			w := f.connect(t)
			enableLogical(w)
			var opened proto.SessionOpened
			open := func() { w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: l.ID}, &opened) }
			open()
			id := opened.Session.Session
			// A renamed owner becomes blocked after the asynchronous delivery
			// check. Wait for that metadata revision before paging the timeline.
			snap := w.until(id, 3*time.Second, func(s proto.Snapshot) bool {
				return mode != "renamed" || s.Meta.SwitchState == "blocked"
			})
			if mode == "external" {
				raw := stringify(snap.Items)
				if len(snap.Items) != 37 || snap.Items[30].HistoryGap != "native_tail_advanced" || strings.Contains(raw, "unknown external append") || snap.Meta.MessageCount != 36 || pd.opens.Load() != 0 || fk.Counts().Opened != 0 {
					t.Fatal("unsafe read-only external tail", len(snap.Items), snap.Meta.MessageCount)
				}
				return
			}
			n := 36
			if !verified {
				n = 31
			}
			// A verified timeline with no gap is a write entry point even while cold;
			// a gap or a read-only alias (renamed instance) stays read-only.
			writable := mode == "verified" || mode == "accepted_only"
			if len(snap.Items) != n || snap.Meta.ReadOnly == writable || snap.Meta.Phase != proto.PhaseCold || snap.Meta.BindingEpoch != 0 {
				t.Fatalf("items %d want %d meta %+v", len(snap.Items), n, snap.Meta)
			}
			ids := map[string]bool{}
			toolIDs := map[string]bool{}
			for i, it := range snap.Items {
				require.That(t, !ids[it.ID] && it.SegmentID != "", "bad identity", it.ID)
				ids[it.ID] = true
				if i == 30 && !verified {
					require.That(t, it.HistoryGap == "handoff_unverified", it)
					continue
				}
				k, instance, j := "A/", "pi", i/2+1
				if i >= 20 && i < 30 {
					k, instance, j = "B/", "other", (i-20)/2+1
				} else if i >= 30 {
					j = (i-30)/2 + 11
				}
				role := "user"
				if i%2 == 1 {
					role = "assistant"
				}
				if k == "A/" && role == "assistant" && (j == 2 || j == 12) {
					if it.Source != instance || it.MessageIndex != i+1 || it.ToolName != "read" || it.ToolID == "" || toolIDs[it.ToolID] || string(it.Arguments) != fmt.Sprintf(`{"ordinal":%d}`, j) {
						t.Fatalf("tool misattributed: %+v", it)
					}
					toolIDs[it.ToolID] = true
					continue
				}
				require.Thatf(t, it.Text == body(k+role, j) && it.Source == instance && it.MessageIndex == i+1, "index %d: %+v", i, it)
			}
			if verified && (snap.Meta.MessageCount != 36 || len(snap.Items[30].Images) != 1 || snap.Items[30].Images[0].Data != "fixture-image") {
				t.Fatal("lost message count or original image")
			}
			raw, e := json.Marshal(snap)
			must(e)
			require.That(t, !strings.Contains(string(raw), "PRIVATE_HANDOFF"), "raw wrapper leaked")
			win := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: id, MaxBytes: 1024})
			require.That(t, win.ItemBase != 0, "wanted a window")
			all := win.Items
			for before := win.ItemBase; before > 0; {
				page := callResult[proto.SessionHistoryPage](w, proto.MethodSessionHistory, proto.SessionHistoryParams{Session: id, Revision: win.Revision, Before: before})
				require.That(t, page.ItemBase < before, page)
				all = append(append([]view.Item(nil), page.Items...), all...)
				before = page.ItemBase
			}
			require.That(t, reflect.DeepEqual(all, snap.Items), "window lost or duplicated blocks")
			if pd.scans.Load() != 1 || fk.HistoryReads(b) != nB+1 || pd.opens.Load() != 0 {
				t.Fatalf("reads %d/%d, opens %d", pd.scans.Load(), fk.HistoryReads(b)-nB, pd.opens.Load())
			}
			// A second negotiated connection reopens by logical ID, not by a native file.
			other := f.connect(t)
			other.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: id})
			enableLogical(other)
			reopened := callResult[proto.SessionOpened](other, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: l.ID})
			require.That(t, reopened.Session.Session == id && reflect.DeepEqual(other.snapshot(id).Items, snap.Items), "reopened timeline differs")
			other.c.CloseNow()
			// Simulate external loss of B's stable cursor. Its original data must not
			// survive a fresh explicit open; A's sealed and active intervals remain.
			fk.Seed("B", work, "replacement", []driver.Record{{ID: "replacement", Role: "user", Text: "untrusted"}})
			open()
			w.fails(proto.CodeConflict, proto.MethodSessionHistory, proto.SessionHistoryParams{Session: id, Revision: win.Revision, Before: 1})
			again := w.snapshot(id)
			if again.Items[20].HistoryGap != "history_unavailable" || again.Items[19].Text != "A/assistant10" {
				t.Fatal("missing middle not isolated", again.Items[20])
			}
			if verified && again.Items[21].Text != "A/user11" {
				t.Fatal("lost suffix", again.Items[21])
			}
			if checkpointed && verified {
				// A single scan of A must keep its valid sealed prefix even if the
				// checkpoint of the later reuse disappeared from the same file.
				fk.Seed("B", work, last, recs)
				rows := strings.SplitAfter(lines.String(), "\n")
				must(os.WriteFile(file, []byte(strings.Join(rows[:len(rows)-3], "")), 0600))
				before := pd.scans.Load()
				open()
				broken := w.snapshot(id)
				if pd.scans.Load() != before+1 || len(broken.Items) != 31 || broken.Items[30].HistoryGap != "history_unavailable" || broken.Items[0].Text != "A/user1" || broken.Items[29].Text != "B/assistant5" {
					t.Fatalf("same-native loss discarded intact history: %d blocks", len(broken.Items))
				}
			}
			require.That(t, pd.opens.Load() == 0 && fk.Counts().Opened == 0, "cold read acquired writer")
		})
	}
}
