package catalog

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const testPrefix = "private handoff prefix: do not index"
const testInput = "private actual prompt: do not index"

func boundary(cursor string) Boundary {
	return Boundary{Cursor: cursor, Branch: "main", Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte("history:"+cursor)))}
}
func segmentList(t *testing.T, s *Store, id string) []Segment {
	t.Helper()
	gs, err := s.Segments(t.Context(), id)
	if err != nil || len(gs) == 0 {
		t.Fatalf("segments: %v, %v", gs, err)
	}
	return gs
}
func planFor(t *testing.T, s *Store, id, op string, target driver.NativeKey, source, after string, end uint64) TransferPlan {
	t.Helper()
	ctx := t.Context()
	l, e := s.Get(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	l, e = s.SelectRoute(ctx, id, target.ID, "", l.SelectionVersion)
	if e != nil {
		t.Fatal(e)
	}
	_, fresh, e := s.RegisterOperation(ctx, Operation{ID: op, LogicalID: id, Route: l.SelectedRoute, Intent: "next", Version: l.SelectionVersion}, []byte(testInput))
	if e != nil || !fresh {
		t.Fatal(fresh, e)
	}
	gs := segmentList(t, s, id)
	g := gs[len(gs)-1]
	return TransferPlan{OperationID: op, Source: g, SourceTail: boundary(source), SourceEnd: end, Target: target, TargetStart: boundary(after), Included: []SeqRange{{g.SeqStart + 1, end}}, Budget: 32768, PrefixBytes: len(testPrefix), PrefixMAC: [32]byte(s.Digest([]byte("prefix\x00" + testPrefix))), InputMAC: [32]byte(s.Digest([]byte("input\x00" + testInput)))}
}
func proof(p TransferPlan) Verification {
	return Verification{p.Target, p.TargetStart, "turn-" + p.OperationID, "item-" + p.OperationID, p.PrefixBytes, p.PrefixMAC, p.InputMAC}
}
func transferOK(t *testing.T, s *Store, p TransferPlan) {
	t.Helper()
	ctx := t.Context()
	if e := s.BeginTransfer(ctx, p); e != nil {
		t.Fatal(e)
	}
	v := proof(p)
	if e := s.CommitHandoff(ctx, p.OperationID, p.Target, v.Receipt, v.MessageID); e != nil {
		t.Fatal(e)
	}
	if e := s.VerifyTransfer(ctx, p.OperationID, v); e != nil {
		t.Fatal(e)
	}
	if _, e := s.AdvanceOperation(ctx, p.OperationID, "accepted", "completed", "", ""); e != nil {
		t.Fatal(e)
	}
}
func TestMultiBackendHandoffSegments(t *testing.T) {
	for _, reuse := range []bool{true, false} {
		t.Run(fmt.Sprint("reuse=", reuse), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "state")
			s := testStore(t, path)
			a, b := native("pi", "a", "/project"), native("other", "b", "/project")
			id := observe(t, s, "first", a).ID
			if e := s.Claim(ctx, id, "other", b); e != nil {
				t.Fatal(e)
			}
			p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
			transferOK(t, s, p)
			back, lower, upper := a, "p10", "p13"
			if !reuse {
				back, lower, upper = native("pi", "a2", "/project"), "", "q3"
				if e := s.Claim(ctx, id, "first", back); e != nil {
					t.Fatal(e)
				}
			}
			q := planFor(t, s, id, "two", back.Key, "b5", lower, 15)
			if reuse {
				drift := q
				drift.TargetStart = boundary("externally_changed")
				if e := s.BeginTransfer(ctx, drift); !errors.Is(e, ErrConflict) {
					t.Fatal("accepted drift", e)
				}
			}
			transferOK(t, s, q)
			gs := segmentList(t, s, id)
			if e := s.Checkpoint(ctx, gs[2], boundary(upper), 18); e != nil {
				t.Fatal(e)
			}
			if e := s.Checkpoint(ctx, gs[2], boundary("stale"), 20); !errors.Is(e, ErrConflict) {
				t.Fatal(e)
			}
			if e := s.Close(); e != nil {
				t.Fatal(e)
			}
			s = testStore(t, path)
			if e := s.RecoverOperations(ctx); e != nil {
				t.Fatal(e)
			}
			gs = segmentList(t, s, id)
			if len(gs) != 3 {
				t.Fatal(gs)
			}
			for i, want := range []struct {
				k                     driver.NativeKey
				after, through, state string
				lo, hi                uint64
			}{{a.Key, "", "p10", "sealed", 0, 10}, {b.Key, "", "b5", "sealed", 10, 15}, {back.Key, lower, upper, "open", 15, 18}} {
				g := gs[i]
				if g.Key != want.k || g.After != want.after || g.Tail != boundary(want.through) || g.SeqStart != want.lo || g.SeqEnd != want.hi || g.State != want.state || g.Ordinal != uint64(i) {
					t.Fatal(g, want)
				}
			}
			m, e := s.CurrentMember(ctx, id)
			if e != nil || m.Key != back.Key {
				t.Fatal(m, e)
			}
			l, e := s.Get(ctx, id)
			if e != nil || l.HistorySeq != 18 {
				t.Fatal(l, e)
			}
			ms, e := s.Members(ctx, id)
			if e != nil || reuse && len(ms) != 2 || !reuse && len(ms) != 3 {
				t.Fatal(ms, e)
			}
			ts, e := s.Transfers(ctx, id)
			if e != nil || len(ts) != 2 || !reflect.DeepEqual(ts[1].TransferPlan, q) || ts[1].TargetSegment != gs[2].ID || ts[1].State != "verified" {
				t.Fatal(ts, e)
			}
			data, e := os.ReadFile(filepath.Join(path, "sessions", "index.sqlite"))
			if e != nil || bytes.Contains(data, []byte(testPrefix)) || bytes.Contains(data, []byte(testInput)) {
				t.Fatal("body in index", e)
			}
		})
	}
}
func TestMultiBackendHandoffBoundaries(t *testing.T) {
	for _, phase := range []string{"registered", "attempting", "not_sent", "accepted", "verified"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "state")
			s := testStore(t, path)
			id := observe(t, s, "first", native("pi", "a", "/project")).ID
			b := native("other", "b", "/project")
			if e := s.Claim(ctx, id, "other", b); e != nil {
				t.Fatal(e)
			}
			p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
			v := proof(p)
			if phase != "registered" {
				if e := s.BeginTransfer(ctx, p); e != nil {
					t.Fatal(e)
				}
				if e := s.BeginTransfer(ctx, p); e == nil {
					t.Fatal("duplicate dispatch grant")
				}
				if _, e := s.AdvanceOperation(ctx, "one", "send_attempting", "accepted", "unsafe", ""); e == nil {
					t.Fatal("bypassed transfer commit")
				}
			}
			switch phase {
			case "accepted", "verified":
				if e := s.CommitHandoff(ctx, "one", b.Key, v.Receipt, ""); e != nil {
					t.Fatal(e)
				}
				if phase == "verified" {
					if e := s.VerifyTransfer(ctx, "one", v); e != nil {
						t.Fatal(e)
					}
				}
			case "not_sent":
				if e := s.FailTransfer(ctx, "one", true, "rejected"); e != nil {
					t.Fatal(e)
				}
			}
			if e := s.Close(); e != nil {
				t.Fatal(e)
			}
			s = testStore(t, path)
			if e := s.RecoverOperations(ctx); e != nil {
				t.Fatal(e)
			}
			if e := s.BeginTransfer(ctx, p); e == nil {
				t.Fatal("restart granted dispatch")
			}
			gs := segmentList(t, s, id)
			o, e := s.Operation(ctx, "one")
			want := map[string]string{"registered": "interrupted_unsent", "attempting": "unknown", "not_sent": "failed", "accepted": "accepted", "verified": "accepted"}[phase]
			if e != nil || o.State != want {
				t.Fatal(o, e)
			}
			if o.State == "accepted" {
				if len(gs) != 2 || gs[1].SeqEnd != 10 || o.Reason != "terminal_unknown" {
					t.Fatal(gs, o)
				}
				for _, alter := range []func(*Verification){func(v *Verification) { v.InputMAC[0] ^= 1 }, func(v *Verification) { v.PrefixMAC[0] ^= 1 }, func(v *Verification) { v.PrefixBytes++ }, func(v *Verification) { v.Target.ID = "other" }, func(v *Verification) { v.Receipt = "other" }, func(v *Verification) { v.Start.Cursor = "wrong" }} {
					bad := v
					alter(&bad)
					if e := s.VerifyTransfer(ctx, "one", bad); !errors.Is(e, ErrConflict) {
						t.Fatal(e)
					}
				}
				if e = s.VerifyTransfer(ctx, "one", v); e != nil {
					t.Fatal(e)
				}
				bad := v
				bad.MessageID = "another"
				if e = s.VerifyTransfer(ctx, "one", bad); !errors.Is(e, ErrConflict) {
					t.Fatal(e)
				}
			} else if len(gs) != 1 || gs[0].State != "open" || gs[0].SeqEnd != 0 {
				t.Fatal("failed attempt published a segment", gs)
			}
			if phase == "attempting" {
				if _, e = s.AcknowledgeOperation(ctx, "one"); e != nil {
					t.Fatal(e)
				}
				if e = s.CheckTail(ctx, id); !errors.Is(e, ErrUnresolved) {
					t.Fatal(e)
				}
				if e = s.CommitHandoff(ctx, "one", b.Key, v.Receipt, v.MessageID); e == nil {
					t.Fatal("ack authorized promotion")
				}
			}
		})
	}
}

func TestMultiBackendHandoffAtomic(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	id := observe(t, s, "a", native("pi", "a", "/project")).ID
	b := native("other", "b", "/project")
	p := planFor(t, s, id, "o", b.Key, "p10", "", 10)
	if e := s.BeginTransfer(ctx, p); !errors.Is(e, ErrOwnership) {
		t.Fatal(e)
	}
	if e := s.Claim(ctx, id, "b", b); e != nil {
		t.Fatal(e)
	}
	bad := p
	bad.Omitted = []SeqRange{{2, 5}}
	if e := s.BeginTransfer(ctx, bad); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	if e := s.BeginTransfer(ctx, p); e != nil {
		t.Fatal(e)
	}
	queued := Operation{ID: "queued", LogicalID: id, Route: b.Key.ID, Version: 1, State: "queued", Intent: "next"}
	if _, fresh, e := s.RegisterOperation(ctx, queued, []byte("a different input")); e != nil || !fresh {
		t.Fatal("failed to enqueue during transfer", e)
	}
	if _, e := s.AdvanceOperation(ctx, queued.ID, "queued", "send_attempting", "", ""); !errors.Is(e, ErrUnresolved) {
		t.Fatal("queued work overtook transfer", e)
	}
	if e := s.Checkpoint(ctx, p.Source, p.SourceTail, 10); !errors.Is(e, ErrUnresolved) {
		t.Fatal("source not frozen", e)
	}
	if _, e := s.db.Exec(`CREATE TEMP TRIGGER simulate_failure BEFORE UPDATE OF stage ON operations WHEN NEW.stage='accepted' BEGIN SELECT RAISE(ABORT,'test failure'); END`); e != nil {
		t.Fatal(e)
	}
	if e := s.CommitHandoff(ctx, "o", b.Key, "turn", "item"); e == nil {
		t.Fatal("expected simulated commit failure")
	}
	gs := segmentList(t, s, id)
	l, e := s.Get(ctx, id)
	if e != nil || len(gs) != 1 || gs[0] != p.Source || l.HistorySeq != 0 {
		t.Fatal(gs, l, e)
	}
	ts, e := s.Transfers(ctx, id)
	if e != nil || len(ts) != 1 || ts[0].State != "attempting" || ts[0].Receipt != "" {
		t.Fatal(ts, e)
	}
	if _, e := s.db.Exec(`DROP TRIGGER simulate_failure`); e != nil {
		t.Fatal(e)
	}
	if e := s.FailTransfer(ctx, "o", false, "io_unknown"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.SelectRoute(ctx, id, "later", "", 1); e != nil {
		t.Fatal(e)
	}
	if e := s.CommitHandoff(ctx, "o", b.Key, "turn", "item"); e != nil {
		t.Fatal(e)
	}
	l, e = s.Get(ctx, id)
	if e != nil || l.SelectedRoute != "later" || l.SelectionVersion != 2 || l.HistorySeq != 10 {
		t.Fatal(l, e)
	}
	o, e := s.Operation(ctx, "o")
	if e != nil || o.State != "accepted" || o.Reason != "terminal_unknown" {
		t.Fatal(o, e)
	}
}
