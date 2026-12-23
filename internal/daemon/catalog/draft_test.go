package catalog

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func draftEvidence() (Intent, driver.Metadata) {
	i := Intent{OperationID: "draft", Instance: "one", Kind: "pi", Namespace: "/store", CWD: "/work", ReservedPath: "sub/a:b.jsonl"}
	key := driver.NativeKey{Kind: i.Kind, Namespace: i.Namespace, ID: "original", Discriminator: "1.a:" + i.ReservedPath}
	return i, driver.Metadata{Key: key, CWD: i.CWD}
}

func TestMultiBackendDraftImmutable(t *testing.T) {
	ctx := t.Context()
	for _, action := range []string{"replace", "release"} {
		t.Run(action, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state")
			s := testStore(t, path)
			i, m := draftEvidence()
			d, err := s.BeginCreate(ctx, i)
			require.NoError(t, err)
			require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
			require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
			s = recoverTestStore(t, s, path)
			pending, err := s.PendingCreates(ctx)
			require.That(t, err == nil && len(pending) == 1 && pending[0].Reserved == nil && pending[0].Received != nil && *pending[0].Received == m.Key, pending, err)
			require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
			if action == "replace" {
				other := m
				other.Key.ID = "new-header"
				err = s.RecordDraft(ctx, i.OperationID, i.Instance, other)
				require.That(t, errors.Is(err, ErrConflict), "overwrote recorded identity", err)
				_, err = s.CommitCreate(ctx, i.OperationID, i.Instance, other)
				require.That(t, errors.Is(err, ErrConflict), "replaced recorded identity", err)
			} else {
				require.That(t, s.EndUnsentCreate(ctx, i.OperationID) != nil, "released recorded identity")
			}
			require.NoError(t, s.MarkCreateUnknown(ctx, i.OperationID))
			require.That(t, s.CheckDraftDiscard(ctx, i.OperationID) != nil, "unknown permitted cleanup")
			require.That(t, s.DiscardEmptyCreate(ctx, i.OperationID) != nil, "unknown discarded")
			l, err := s.CommitCreate(ctx, i.OperationID, i.Instance, m)
			require.That(t, err == nil && l.ID == d.ID, l, err)
		})
	}
}

func TestMultiBackendDraftUnsettled(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, steps := range [][]string{
		{"registered"}, {"queued"}, {"send_attempting"}, {"send_attempting", "accepted"},
		{"send_attempting", "unknown"}, {"send_attempting", "unknown", "acknowledged"},
	} {
		t.Run(steps[len(steps)-1], func(t *testing.T) {
			s := testStore(t, filepath.Join(t.TempDir(), "state"))
			i, m := draftEvidence()
			d, err := s.BeginCreate(ctx, i)
			require.NoError(t, err)
			require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
			require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
			require.NoError(t, s.CheckDraftDiscard(ctx, i.OperationID))
			op := Operation{ID: "send", LogicalID: d.ID, Route: "r", LocalRoute: true, Intent: "next"}
			_, fresh, err := s.RegisterOperation(ctx, op, []byte("input"))
			require.That(t, err == nil && fresh, fresh, err)
			from := "registered"
			for _, to := range steps {
				if from != to {
					advanceTestOperation(t, s, op.ID, from, to, "")
				}
				from = to
			}
			err = s.CheckDraftDiscard(ctx, i.OperationID)
			require.That(t, errors.Is(err, ErrUnresolved), "allowed cleanup with unsettled delivery", err)
			err = s.DiscardEmptyCreate(ctx, i.OperationID)
			require.That(t, errors.Is(err, ErrUnresolved), "discarded with unsettled delivery", err)
			pending, err := s.PendingCreates(ctx)
			require.That(t, err == nil && len(pending) == 1 && pending[0].LogicalID == d.ID && pending[0].Received != nil && *pending[0].Received == m.Key, pending, err)
		})
	}
}

func TestMultiBackendDraftReceipt(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	i, m := draftEvidence()
	req := []byte("client request")
	d, err := s.BeginClientCreate(ctx, i, req)
	require.NoError(t, err)
	checkNoReceipt := func() {
		t.Helper()
		p, err := s.PendingCreates(ctx)
		require.That(t, err == nil && len(p) == 1 && p[0].ReservedPath == i.ReservedPath && p[0].Reserved == nil && p[0].Received == nil, p, err)
	}
	checkNoReceipt()
	err = s.RecordDraft(ctx, i.OperationID, i.Instance, m)
	require.That(t, errors.Is(err, ErrConflict), "path without lease", err)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	checkNoReceipt()
	for _, field := range []string{"instance", "kind", "namespace", "cwd", "path", "lease"} {
		instance, bad := i.Instance, m
		switch field {
		case "instance":
			instance = "two"
		case "kind":
			bad.Key.Kind = "other"
		case "namespace":
			bad.Key.Namespace = "/other"
		case "cwd":
			bad.CWD = "/other"
		case "path":
			bad.Key.Discriminator = "1.a:other.jsonl"
		case "lease":
			bad.Key.Discriminator = "1.b:" + i.ReservedPath
		}
		err = s.RecordDraft(ctx, i.OperationID, instance, bad)
		require.That(t, errors.Is(err, ErrConflict), field, err)
	}
	checkNoReceipt()
	require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
	ref, err := s.NativeRef(ctx, d.ID)
	require.That(t, err == nil && !ref.Present() && len(listing(t, s, "", false)) == 0, ref, err)
	replay, err := s.LookupClientCreate(ctx, i.OperationID, req)
	require.That(t, err == nil && !replay.Dispatch && replay.Stage == "creating" && replay.ClientResult == "pending", replay, err)
	p, err := s.PendingCreates(ctx)
	require.That(t, err == nil && len(p) == 1 && p[0].Received != nil && *p[0].Received == m.Key, p, err)
	raw, err := json.Marshal(p[0])
	require.That(t, err == nil && !bytes.Contains(raw, []byte(m.Key.ID)) && !bytes.Contains(raw, []byte("Received")), string(raw), err)
	require.NoError(t, s.FinishClientCreate(ctx, i.OperationID, req, true))
	require.NoError(t, s.CheckDraftDiscard(ctx, i.OperationID))
	require.NoError(t, s.DiscardEmptyCreate(ctx, i.OperationID))
	replay, err = s.LookupClientCreate(ctx, i.OperationID, req)
	require.That(t, err == nil && !replay.Dispatch && replay.Stage == "discarded_empty" && replay.ClientResult == "opened", replay, err)
}

func TestDraftTailRequiresDispatchAndReceipt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, tc := range []string{"lease", "unknown", "missing-dispatch", "other-source", "lost-fence", "terminal", "accepted", "acknowledged"} {
		t.Run(tc, func(t *testing.T) {
			s := testStore(t, "")
			i, m := draftEvidence()
			d, err := s.BeginCreate(ctx, i)
			require.NoError(t, err)
			require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
			if tc != "lease" {
				require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
			}
			op := Operation{ID: "submit", LogicalID: d.ID, Route: "r", LocalRoute: true, Intent: "next"}
			_, fresh, err := s.RegisterOperation(ctx, op, []byte("first"))
			require.That(t, err == nil && fresh, fresh, err)
			advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
			if tc == "unknown" || tc == "acknowledged" || tc == "lost-fence" {
				advanceTestOperation(t, s, op.ID, "send_attempting", "unknown", "")
				if tc != "unknown" {
					_, err = s.AcknowledgeOperation(ctx, op.ID)
					require.NoError(t, err)
				}
			} else {
				advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "")
			}
			switch tc {
			case "terminal":
				advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
			case "missing-dispatch":
				require.NoError(t, updateOne(s.db.Exec(`UPDATE native_dispatch SET dispatched=NULL WHERE operation_id=?`, op.ID)))
			case "other-source":
				require.NoError(t, updateOne(s.db.Exec(`UPDATE native_dispatch SET origin_id='elsewhere' WHERE operation_id=?`, op.ID)))
			case "lost-fence":
				require.NoError(t, updateOne(s.db.Exec(`DELETE FROM tail_fences WHERE operation_id=?`, op.ID)))
			}
			before, err := s.Operation(ctx, op.ID)
			require.NoError(t, err)
			_, err = s.CommitDraftTail(ctx, i.OperationID, i.Instance, m)
			cur, readErr := s.NativeRef(ctx, d.ID)
			if tc == "accepted" || tc == "acknowledged" {
				require.That(t, err == nil && readErr == nil && cur.Present() && cur.Key == m.Key, err, readErr, cur)
			} else {
				require.That(t, err != nil && readErr == nil && !cur.Present(), "unexpected promotion", err, readErr, cur)
			}
			after, err := s.Operation(ctx, op.ID)
			require.That(t, err == nil && before == after, before, after, err)
		})
	}
}

func TestMultiBackendDraftReservationOnly(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	i, m := draftEvidence()
	i.ReservedPath, i.Reserved = "", &m.Key
	_, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.That(t, errors.Is(s.RecordDraft(ctx, i.OperationID, i.Instance, m), ErrConflict), "recorded a non-path draft")
	require.That(t, s.CheckDraftDiscard(ctx, i.OperationID) != nil, "allowed removal of exact reservation")
	require.That(t, s.DiscardEmptyCreate(ctx, i.OperationID) != nil, "discarded exact reservation")
	p, err := s.PendingCreates(ctx)
	require.That(t, err == nil && len(p) == 1 && p[0].Reserved != nil && *p[0].Reserved == m.Key && p[0].Received == nil, p, err)
	require.NoError(t, s.MarkCreateUnknown(ctx, i.OperationID))
	_, err = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
	require.NoError(t, err)
}

// Settings entries can make discovery observe the same authenticated
// file before the user has sent anything. This is not a competing identity.
func TestMultiBackendDraftObservedShell(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	i, m := draftEvidence()
	_, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	require.That(t, observe(t, s, i.Instance, m).ID == "")
	require.That(t, s.CheckDraftDiscard(ctx, i.OperationID) != nil, "lease alone resolved a candidate")
	require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
	require.NoError(t, s.CheckDraftDiscard(ctx, i.OperationID))
	require.NoError(t, s.DiscardEmptyCreate(ctx, i.OperationID))
	replay, err := s.BeginCreate(ctx, i)
	require.That(t, err == nil && replay.Stage == "discarded_empty" && !replay.Dispatch, err, replay)
}

func TestMultiBackendDraftDiscardScan(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	i, shell := draftEvidence()
	known := shell
	known.Key.ID, known.Key.Discriminator = "known", "2.b:known.jsonl"
	owner := observe(t, s, "probe", known)
	d, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, shell))

	begin := func(instance, ns string) ScanToken {
		t.Helper()
		tok, err := s.BeginScan(ctx, instance, ns)
		require.NoError(t, err)
		return tok
	}
	creator, alias := begin(i.Instance, i.Namespace), begin("alias", i.Namespace)
	probe, other := begin("probe", i.Namespace), begin(i.Instance, "/other")
	require.NoError(t, s.FinishScan(ctx, probe, true))
	// Both walks read metadata while the reservation still fenced the path.
	competing := shell
	competing.Key.ID, competing.Key.Discriminator = "replacement", "3.c:"+i.ReservedPath
	require.NoError(t, s.CheckDraftDiscard(ctx, i.OperationID))
	require.NoError(t, s.DiscardEmptyCreate(ctx, i.OperationID))

	stale := func(tok ScanToken, m driver.Metadata) {
		t.Helper()
		l, changed, err := s.ObserveScan(ctx, tok, m)
		_, resolveErr := s.Resolve(ctx, m.Key)
		if !errors.Is(err, ErrStaleScan) || changed || l.ID != "" || !errors.Is(resolveErr, sql.ErrNoRows) {
			t.Errorf("%s: stale observation returned owner=%q changed=%v err=%v resolve=%v", tok.Instance, l.ID, changed, err, resolveErr)
		}
		if err := s.FinishScan(ctx, tok, true); !errors.Is(err, ErrStaleScan) {
			t.Errorf("%s: stale completion: %v", tok.Instance, err)
		}
	}
	stale(creator, shell)
	stale(alias, competing)
	changed, err := s.NoteMissing(ctx, probe, known.Key, driver.ErrNotFound)
	if !errors.Is(err, ErrStaleScan) || changed {
		t.Errorf("stale probe changed=%v err=%v", changed, err)
	}
	visible := listing(t, s, "", false)
	require.That(t, len(visible) == 1 && visible[0].ID == owner.ID, visible)
	member, err := s.NativeRef(ctx, owner.ID)
	require.That(t, err == nil && member.Key == known.Key && member.Availability == "available", member, err)
	require.NoError(t, s.FinishScan(ctx, other, true))

	fresh := begin("alias", i.Namespace)
	require.That(t, errors.Is(s.DiscardEmptyCreate(ctx, i.OperationID), sql.ErrNoRows), "discarded twice")
	replay, err := s.BeginCreate(ctx, i)
	require.That(t, err == nil && !replay.Dispatch && replay.ID == d.ID && replay.Stage == "discarded_empty", replay, err)
	var target, receipt string
	err = s.rd.QueryRowContext(ctx, `SELECT target_native,native_receipt FROM operations WHERE operation_id=?`, i.OperationID).Scan(&target, &receipt)
	require.That(t, err == nil && target == keyID(shell.Key) && receipt == "pi-lease:1.a", target, receipt, err)
	l, changed, err := s.ObserveScan(ctx, fresh, competing)
	require.That(t, err == nil && changed && l.ID != "" && l.ID != d.ID, l, changed, err)
	require.NoError(t, s.FinishScan(ctx, fresh, true))
}

func TestMultiBackendDraftQuarantine(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	i, m := draftEvidence()
	_, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
	require.NoError(t, s.CheckDraftDiscard(ctx, i.OperationID))
	other := m
	other.Key.ID = "competing"
	require.That(t, observe(t, s, i.Instance, other).ID == "", "competing candidate published")
	require.That(t, s.CheckDraftDiscard(ctx, i.OperationID) != nil, "candidate permitted cleanup")
	require.That(t, errors.Is(s.RecordDraft(ctx, i.OperationID, i.Instance, m), ErrConflict), "ignored competing candidate")
	// A candidate can arrive after preflight but before the actor reports removal.
	require.NoError(t, s.DiscardEmptyCreate(ctx, i.OperationID))
	replay, err := s.BeginCreate(ctx, i)
	require.That(t, err == nil && replay.Stage == "create_unknown" && !replay.Dispatch, replay, err)
	_, err = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
	require.That(t, errors.Is(err, ErrConflict), "lost competing evidence", err)
}

func TestMultiBackendDraftMalformed(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	i, m := draftEvidence()
	_, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	for _, bad := range []string{
		"", "not-json", `["pi","/store","id","1.a:sub/a:b.jsonl","extra"]`,
		`["pi","/other","id","1.a:sub/a:b.jsonl"]`, `["pi","/store","id","1.a:other.jsonl"]`,
		`["pi","/store","id","1.b:sub/a:b.jsonl"]`,
	} {
		require.NoError(t, updateOne(s.db.Exec(`UPDATE operations SET target_native=? WHERE operation_id=?`, bad, i.OperationID)))
		_, err = s.PendingCreates(ctx)
		require.That(t, err != nil, "accepted invalid receipt", bad)
		require.That(t, s.CheckDraftDiscard(ctx, i.OperationID) != nil, "invalid receipt permitted removal", bad)
		_, err = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
		require.That(t, errors.Is(err, ErrConflict), "replaced invalid receipt", bad, err)
	}
}
