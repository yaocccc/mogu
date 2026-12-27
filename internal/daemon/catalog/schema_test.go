package catalog

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// The v14 schema states the binding and intent invariants itself, so a
// faulty write path cannot persist a half-bound session or a partial intent.
func TestSchemaRejectsInconsistentRows(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	row := observe(t, s, "inst", native("n", "bound", "/project"))
	draft, err := s.BeginCreate(ctx, Intent{OperationID: "draft", Instance: "inst", Kind: "test", Namespace: "n", CWD: "/project"})
	require.NoError(t, err)
	settled, err := s.BeginCreate(ctx, Intent{OperationID: "settled", Instance: "inst", Kind: "test", Namespace: "n", CWD: "/other"})
	require.NoError(t, err)
	_, err = s.CommitCreate(ctx, "settled", "inst", native("n", "settled-native", "/other"))
	require.NoError(t, err)
	_ = settled
	for name, stmt := range map[string]string{
		"delegated creation":             `UPDATE operations SET delegated=1 WHERE operation_id='draft'`,
		"result on ordinary operation":   `UPDATE operations SET result_digest=zeroblob(32) WHERE operation_id='draft'`,
		"self delegation":                `UPDATE sessions SET delegated_by=logical_id WHERE logical_id='` + row.ID + `'`,
		"draft with native key":          `UPDATE sessions SET native_key='x' WHERE logical_id='` + draft.ID + `'`,
		"partial native binding":         `UPDATE sessions SET instance=NULL WHERE logical_id='` + row.ID + `'`,
		"draft certificate":              `UPDATE sessions SET settings_state='confirmed' WHERE logical_id='` + draft.ID + `'`,
		"unknown availability":           `UPDATE sessions SET availability='gone' WHERE logical_id='` + row.ID + `'`,
		"create without intent":          `UPDATE operations SET intent_driver=NULL WHERE operation_id='draft'`,
		"settled create with quarantine": `UPDATE operations SET uncertain_keys='["k"]' WHERE operation_id='settled'`,
		"submit with quarantine":         `INSERT INTO operations(operation_id,logical_id,kind,stage,request_digest,created,updated,uncertain_keys) VALUES('sq','` + row.ID + `','submit:next','registered',zeroblob(32),0,0,'["k"]')`,
		"submit with create fields":      `INSERT INTO operations(operation_id,logical_id,kind,stage,request_digest,created,updated,intent_driver) VALUES('s','` + row.ID + `','submit:next','registered',zeroblob(32),0,0,'test')`,
	} {
		_, err := s.db.ExecContext(ctx, stmt)
		require.That(t, err != nil && strings.Contains(err.Error(), "CHECK"), name, err)
	}
}

// Every query that replaced a dedicated table must keep its index.
func TestReplacementQueriesUseIndexes(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := s.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
			out = append(out, detail)
		}
		require.NoError(t, rows.Err())
		return strings.Join(out, "\n")
	}
	blockedSQL := `SELECT reserved_key,native_receipt,intent_cwd,stage='creating'
		FROM operations WHERE intent_driver=? AND intent_namespace=? AND ` + pendingCreate + `
		UNION ALL SELECT c.value,'','',0 FROM operations o, json_each(o.uncertain_keys) c
		WHERE o.intent_driver=? AND o.intent_namespace=? AND o.kind='create' AND o.stage IN ('creating','create_unknown') AND c.value=?`
	uncertainDeliverySQL := `SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND (tail_fenced=1 OR (kind IN ` + submitKinds + ` AND ` + unresolvedSubmit + `) OR (kind='create' AND stage='create_unknown')))`
	for name, c := range map[string]struct {
		query, index, forbid string
		args                 []any
	}{
		"pending creates":    {intentSelect + ` ORDER BY +o.operation_id`, "pending_creates", "sqlite_autoindex_operations_1", nil},
		"namespace intents":  {intentSelect + ` AND o.intent_driver=? AND o.intent_namespace=?`, "pending_creates", "", []any{"k", "n"}},
		"reserved path":      {`SELECT EXISTS(SELECT 1 FROM operations WHERE intent_driver=? AND intent_namespace=? AND reserved_key=? AND ` + pendingCreate + `)`, "pending_creates", "", []any{"k", "n", "p"}},
		"blocked union":      {blockedSQL, "pending_creates", "SCAN operations", []any{"k", "n", "k", "n", "key"}},
		"quarantine check":   {`SELECT EXISTS(SELECT 1 FROM operations WHERE ` + uncertainMatch + ` AND json_array_length(coalesce(uncertain_keys,'[]'))>=?)`, "pending_creates", "", []any{"k", "n", "key", "p", "l", "/c", "/c", "key", 1024}},
		"uncertain delivery": {uncertainDeliverySQL, "operations_session", "", []any{"id"}},
		"tail and delivery":  {`SELECT EXISTS(SELECT 1 FROM operations WHERE logical_id=? AND tail_fenced=1)`, "operations_session", "", []any{"id"}},
		"settled mutation":   {`SELECT ` + mutationSettled + ` FROM sessions l WHERE l.logical_id=?`, "operations_session", "", []any{"id"}},
		"location owners":    {`SELECT native_key FROM sessions WHERE driver=? AND namespace=?`, "sqlite_autoindex_sessions", "", []any{"k", "n"}},
	} {
		got := plan(c.query, c.args...)
		require.That(t, strings.Contains(got, c.index) && (c.forbid == "" || !strings.Contains(got, c.forbid)), name, got)
	}
}

// A creation that collected too many candidates keeps discovery incomplete
// instead of silently dropping one from quarantine.
func TestUncertainKeysCapFailsClosed(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	_, err := s.BeginCreate(ctx, Intent{OperationID: "draft", Instance: "inst", Kind: "test", Namespace: "n", CWD: "/project"})
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, `WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<?)
		UPDATE operations SET uncertain_keys=(SELECT json_group_array('k'||i) FROM c) WHERE operation_id='draft'`, maxUncertainKeys)
	require.NoError(t, err)
	_, _, err = s.Observe(ctx, "inst", native("n", "one-more", "/project"))
	require.That(t, errors.Is(err, ErrUnresolved), err)
	n, err := s.Resolve(ctx, native("n", "one-more", "/project").Key)
	require.That(t, errors.Is(err, sql.ErrNoRows), "published a key past the quarantine cap", n, err)
}
