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
	"github.com/yaocccc/mogu/internal/require"
)

const testPrefix = "private handoff prefix: do not index"
const testInput = "private actual prompt: do not index"

func boundary(cursor string) Boundary {
	return Boundary{Cursor: cursor, Branch: "main", Fingerprint: fmt.Sprintf("%x", sha256.Sum256([]byte("history:"+cursor)))}
}
func segmentList(t *testing.T, s *Store, id string) []Segment {
	t.Helper()
	gs, err := s.Segments(t.Context(), id)
	require.Thatf(t, err == nil && len(gs) != 0, "segments: %v, %v", gs, err)
	return gs
}
func planFor(t *testing.T, s *Store, id, op string, target driver.NativeKey, source, after string, end uint64) TransferPlan {
	t.Helper()
	ctx := t.Context()
	l, e := s.Get(ctx, id)
	require.NoError(t, e)
	l, e = s.SelectRoute(ctx, id, target.ID, "", l.SelectionVersion)
	require.NoError(t, e)
	_, fresh, e := s.RegisterOperation(ctx, Operation{ID: op, LogicalID: id, Route: l.SelectedRoute, Intent: "next", Version: l.SelectionVersion}, []byte(testInput))
	require.That(t, e == nil && fresh, fresh, e)
	// A legacy index has an initial open segment even before a transfer.
	_, e = s.db.Exec(`INSERT INTO segments(segment_id,logical_id,ordinal,native_key,state)
		SELECT 'root-'||logical_id,logical_id,0,native_key,'open' FROM native_sessions
		WHERE logical_id=? AND NOT EXISTS(SELECT 1 FROM segments WHERE logical_id=?) ORDER BY rowid LIMIT 1`, id, id)
	require.NoError(t, e)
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
	require.NoError(t, s.BeginTransfer(ctx, p))
	v := proof(p)
	require.NoError(t, s.CommitHandoff(ctx, p.OperationID, p.Target, v.Receipt, v.MessageID))
	require.NoError(t, s.VerifyTransfer(ctx, p.OperationID, v))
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
			require.NoError(t, s.Claim(ctx, id, "other", b))
			p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
			transferOK(t, s, p)
			back, lower, upper := a, "p10", "p13"
			if !reuse {
				back, lower, upper = native("pi", "a2", "/project"), "", "q3"
				require.NoError(t, s.Claim(ctx, id, "first", back))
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
			require.NoError(t, s.Checkpoint(ctx, gs[2], boundary(upper), 18))
			if e := s.Checkpoint(ctx, gs[2], boundary("stale"), 20); !errors.Is(e, ErrConflict) {
				t.Fatal(e)
			}
			require.NoError(t, s.Close())
			s = testStore(t, path)
			require.NoError(t, s.RecoverOperations(ctx))
			gs = segmentList(t, s, id)
			require.That(t, len(gs) == 3, gs)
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
			require.That(t, e == nil && m.Key == back.Key, m, e)
			l, e := s.Get(ctx, id)
			require.That(t, e == nil && l.HistorySeq == 18, l, e)
			ms, e := s.Members(ctx, id)
			require.That(t, e == nil && (!reuse || len(ms) == 2) && (reuse || len(ms) == 3), ms, e)
			ts, e := s.Transfers(ctx, id)
			require.That(t, e == nil && len(ts) == 2 && reflect.DeepEqual(ts[1].TransferPlan, q) && ts[1].TargetSegment == gs[2].ID && ts[1].State == "verified", ts, e)
			data, e := os.ReadFile(filepath.Join(path, "sessions", "index.sqlite"))
			require.That(t, e == nil && !bytes.Contains(data, []byte(testPrefix)) && !bytes.Contains(data, []byte(testInput)), "body in index", e)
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
			require.NoError(t, s.Claim(ctx, id, "other", b))
			p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
			v := proof(p)
			if phase != "registered" {
				require.NoError(t, s.BeginTransfer(ctx, p))
				if e := s.BeginTransfer(ctx, p); e == nil {
					t.Fatal("duplicate dispatch grant")
				}
				if _, e := s.AdvanceOperation(ctx, "one", "send_attempting", "accepted", "unsafe", ""); e == nil {
					t.Fatal("bypassed transfer commit")
				}
			}
			switch phase {
			case "accepted", "verified":
				require.NoError(t, s.CommitHandoff(ctx, "one", b.Key, v.Receipt, ""))
				if phase == "verified" {
					require.NoError(t, s.VerifyTransfer(ctx, "one", v))
				}
			case "not_sent":
				require.NoError(t, s.FailTransfer(ctx, "one", true, "rejected"))
			}
			require.NoError(t, s.Close())
			s = testStore(t, path)
			require.NoError(t, s.RecoverOperations(ctx))
			if e := s.BeginTransfer(ctx, p); e == nil {
				t.Fatal("restart granted dispatch")
			}
			gs := segmentList(t, s, id)
			o, e := s.Operation(ctx, "one")
			want := map[string]string{"registered": "interrupted_unsent", "attempting": "unknown", "not_sent": "failed", "accepted": "accepted", "verified": "accepted"}[phase]
			require.That(t, e == nil && o.State == want, o, e)
			if o.State == "accepted" {
				require.That(t, len(gs) == 2 && gs[1].SeqEnd == 10 && o.Reason == "terminal_unknown", gs, o)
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
	require.NoError(t, s.Claim(ctx, id, "b", b))
	bad := p
	bad.Omitted = []SeqRange{{2, 5}}
	if e := s.BeginTransfer(ctx, bad); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	require.NoError(t, s.BeginTransfer(ctx, p))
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
	require.That(t, e == nil && len(gs) == 1 && gs[0] == p.Source && l.HistorySeq == 0, gs, l, e)
	ts, e := s.Transfers(ctx, id)
	require.That(t, e == nil && len(ts) == 1 && ts[0].State == "attempting" && ts[0].Receipt == "", ts, e)
	if _, e := s.db.Exec(`DROP TRIGGER simulate_failure`); e != nil {
		t.Fatal(e)
	}
	require.NoError(t, s.FailTransfer(ctx, "o", false, "io_unknown"))
	if _, e = s.SelectRoute(ctx, id, "later", "", 1); e != nil {
		t.Fatal(e)
	}
	require.NoError(t, s.CommitHandoff(ctx, "o", b.Key, "turn", "item"))
	l, e = s.Get(ctx, id)
	require.That(t, e == nil && l.SelectedRoute == "later" && l.SelectionVersion == 2 && l.HistorySeq == 10, l, e)
	o, e := s.Operation(ctx, "o")
	require.That(t, e == nil && o.State == "accepted" && o.Reason == "terminal_unknown", o, e)
}
