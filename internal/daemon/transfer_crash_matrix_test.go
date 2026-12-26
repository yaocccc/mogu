//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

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

func crashRoot(t *testing.T) string {
	t.Helper()
	preflightCrash(t)
	sandbox := os.Getenv("MOGU_E2E")
	ok, _ := filepath.Match("/tmp/mogu-e2e.??????", sandbox)
	require.That(t, ok, "run the crash matrix in the test sandbox")
	root, e := os.MkdirTemp(sandbox, "mogu-e2e.crash-")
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
