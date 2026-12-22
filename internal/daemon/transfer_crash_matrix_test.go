//go:build linux

package daemon_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type nativeJournal struct {
	creates, receives, effects, exits int
	receivedID, receipt, native       string
}

func journal(t *testing.T, root string) nativeJournal {
	t.Helper()
	var j nativeJournal
	b, e := os.ReadFile(filepath.Join(root, "native.jsonl"))
	if os.IsNotExist(e) {
		return j
	}
	require.NoError(t, e)
	for _, line := range bytes.SplitAfter(b, []byte{'\n'}) {
		if !bytes.HasSuffix(line, []byte{'\n'}) {
			continue
		}
		var v struct{ Event, Receipt, Native string }
		require.NoError(t, json.Unmarshal(line, &v))
		switch v.Event {
		case "create":
			j.creates++
			j.native = v.Native
		case "receive":
			j.receives++
			j.receivedID = v.Receipt
		case "effect":
			j.effects++
			j.receipt = v.Receipt
		case "exit":
			j.exits++
		default:
			t.Fatal(v)
		}
	}
	return j
}

// Compare the actual cut with the recovered catalog, including reservations
// that were never redirected and therefore have no public target on the submit.
type crashDestination struct {
	id, createID, path string
	key                driver.NativeKey
}

func inspectCrashDestination(t *testing.T, root, source, native, pendingState string) crashDestination {
	t.Helper()
	idx, err := catalog.Open(filepath.Join(root, "state"), backend.IndexFormat())
	require.NoError(t, err)
	defer func() { require.NoError(t, idx.Close()) }()
	ctx := t.Context()
	m, err := idx.CurrentMember(ctx, source)
	src := driver.NativeKey{Kind: "fake", Namespace: "source", ID: "stable"}
	require.That(t, err == nil && m.Instance == "source" && m.Key == src, m, err)
	page, err := idx.ListPage(ctx, root, false, 10, "")
	require.NoError(t, err)
	rows := page.Rows
	intents, err := idx.PendingCreates(ctx)
	require.NoError(t, err)
	ns := filepath.Join(root, "agent", "sessions")
	if len(rows) == 2 {
		require.That(t, len(intents) == 0, rows, intents)
		if rows[0].ID != source {
			rows[0], rows[1] = rows[1], rows[0]
		}
		require.That(t, rows[0].ID == source && rows[1].ID != source, rows)
		id := rows[1].ID
		m, err = idx.CurrentMember(ctx, id)
		require.That(t, err == nil && m.Instance == "pi" && m.Key.Kind == "pi" &&
			m.Key.Namespace == ns && native != "" && m.Key.ID == native, m, err, native)
		return crashDestination{id: id, key: m.Key}
	}
	require.That(t, len(rows) == 1 && rows[0].ID == source, rows)
	if len(intents) == 0 {
		require.That(t, native == "", native)
		return crashDestination{}
	}
	require.That(t, len(intents) == 1, intents)
	i := intents[0]
	require.That(t, i.LogicalID != "" && i.LogicalID != source && i.Instance == "pi" && i.Kind == "pi" &&
		i.Namespace == ns && i.CWD == root && i.ReservedPath != "" && i.Reserved == nil, i)
	_, err = idx.CurrentMember(ctx, i.LogicalID)
	require.That(t, errors.Is(err, sql.ErrNoRows), "guessed native ownership", err)
	op, err := idx.Operation(ctx, i.OperationID)
	require.That(t, err == nil && op.Kind == "create" && op.State == pendingState && op.LogicalID == i.LogicalID, op, err)
	data, err := os.ReadFile(filepath.Join(ns, i.ReservedPath))
	if native == "" {
		require.That(t, os.IsNotExist(err), err)
	} else {
		require.NoError(t, err)
		var header struct{ ID string }
		require.NoError(t, json.Unmarshal(bytes.SplitN(data, []byte{'\n'}, 2)[0], &header))
		require.That(t, header.ID == native, header, native)
	}
	return crashDestination{id: i.LogicalID, createID: i.OperationID, path: i.ReservedPath}
}

func crashRoot(t *testing.T) string {
	t.Helper()
	preflightCrash(t)
	root, e := os.MkdirTemp("/tmp", "mogu-e2e.crash-")
	require.NoError(t, e)
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	for _, dir := range []string{"home", "agent", "state", "codex", "tmp", "run"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0700))
	}
	for dst, src := range map[string]string{"pi": "testdata/crash_pi.py", "fake_rpc.py": "../../tests/fake_rpc.py"} {
		b, e := os.ReadFile(src)
		require.NoError(t, e)
		crashFile(t, filepath.Join(root, dst), b, 0700)
	}
	writeTransferModels(t, filepath.Join(root, "agent"), 200000)
	return root
}

func crashPiRoute(t *testing.T, w *wire, root string) string {
	t.Helper()
	models := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": root})
	route := routeIDFor(models, "pi", "fixture-model")
	require.That(t, route != "", models)
	return route
}
