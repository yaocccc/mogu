package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestIndexFormatV10(t *testing.T) {
	// DDL in creation order, joined by newlines, before format injection.
	sum := sha256.Sum256([]byte(strings.Join(testFormat.schema(), "\n")))
	require.That(t, schemaVersion == 10 && base64.StdEncoding.EncodeToString(sum[:]) == "psT7MN/2jU+t+qBEpjQ6z9xjtiTc+7M7UwMFxrDTMsA=", "v10 DDL changed")
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	s := testStore(t, state)
	i, m := draftEvidence()
	request := []byte("client request")
	d, err := s.BeginClientCreate(ctx, i, request)
	require.NoError(t, err)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	require.NoError(t, s.RecordDraft(ctx, i.OperationID, i.Instance, m))
	var path, lease, target string
	var digest, client []byte
	err = s.db.QueryRowContext(ctx, `SELECT reserved_key,native_receipt,target_native,request_digest,client_digest
		FROM create_intents JOIN operations USING(operation_id) JOIN client_creates USING(operation_id)`).Scan(&path, &lease, &target, &digest, &client)
	require.NoError(t, err)
	require.That(t, path == "pi-path:sub/a:b.jsonl" && lease == "pi-lease:1.a" &&
		target == `["pi","/store","original","1.a:sub/a:b.jsonl"]`, path, lease, target)
	raw := `{"OperationID":"draft","LogicalID":"","Instance":"one","Kind":"pi","Namespace":"/store","CWD":"/work","Reserved":null,"ReservedPath":"sub/a:b.jsonl"}`
	require.That(t, bytes.Equal(s.Digest([]byte(raw)), digest) && bytes.Equal(s.Digest(request), client), "create digest changed")
	require.NoError(t, s.Close())

	// Removing a linked codec is not the same as disabling an instance.
	if other, err := Open(state, driver.NewIndexFormat(testFormat.SettingsTable(), nil)); err == nil {
		other.Close()
		t.Fatal("opened an opaque reservation without its codec")
	}
	s = testStore(t, state)
	replay, err := s.BeginClientCreate(ctx, i, request)
	require.That(t, err == nil && replay.ID == d.ID && !replay.Dispatch, replay, err)
	got, err := s.DraftReceipt(ctx, d.ID)
	require.That(t, err == nil && got.Received != nil && *got.Received == m.Key, got, err)
}

func TestIndexIdentifierValidation(t *testing.T) {
	for _, name := range []string{"", "x;SELECT 1", "main.name", "x\x00"} {
		f := driver.NewIndexFormat(name, nil)
		if s, err := Open("", f); err == nil {
			s.Close()
			t.Errorf("accepted %q", name)
		} else if !errors.Is(err, errIndexSchema) {
			t.Fatal(err)
		}
		if _, err := ResetIndex(t.TempDir(), f); !errors.Is(err, errIndexSchema) {
			t.Fatal(err)
		}
	}
}

func TestExactKeysDoNotImplyAuthority(t *testing.T) {
	ctx := t.Context()
	state := filepath.Join(t.TempDir(), "state")
	s := testStore(t, state)
	i, m := draftEvidence()
	i.Kind, m.Key.Kind = "test", "test"
	_, err := s.BeginCreate(ctx, i)
	require.That(t, errors.Is(err, ErrConflict), "unsupported path", err)
	i.ReservedPath, i.Reserved = "", &m.Key
	d, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	s = testStore(t, state)
	pending, err := s.CreatePending(ctx, m)
	require.That(t, err == nil && pending, "lost exact reservation", err)
	_, err = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
	require.NoError(t, err)
	require.That(t, s.CheckNativeMutation(ctx, d.ID, m.Key) != nil &&
		s.RecordNativeName(ctx, d.ID, m.Key, "changed") != nil &&
		s.RecordScopedNativeName(ctx, d.ID, m.Key, "changed") != nil &&
		s.RecordNativeDeletion(ctx, d.ID, m.Key) != nil, "mutation inferred from membership")
	l, err := s.SelectRoute(ctx, d.ID, "route", "", 0)
	require.NoError(t, err)
	op := Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}
	stageTestTurn(t, s, op, "input", "turn")
	require.NoError(t, s.RecoverOperations(ctx))
	candidates, err := s.TurnCandidates(ctx, l.ID)
	require.That(t, err == nil && len(candidates) == 1, candidates, err)
	_, err = s.ResolveTurn(ctx, m.Key, candidates[0], driver.TurnCompleted)
	require.That(t, errors.Is(err, ErrConflict), "settled without evidence authority", err)
}
