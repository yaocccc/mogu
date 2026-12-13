package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestReadPreviewValidatesHeaderAndPreservesNativeBranch(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "history.jsonl")
	contents := `{"type":"session","id":"saved","cwd":"/project"}` + "\n" +
		`{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"history"}]}}` + "\n"
	require.NoError(t, os.WriteFile(path, []byte(contents), 0600))
	header, raw, err := ReadPreview(path)
	if err != nil || header.ID != "saved" || header.Cwd != "/project" || !strings.Contains(string(raw), `"leafId":"u"`) {
		t.Fatalf("preview: %#v %s %v", header, raw, err)
	}
	want, _ := ReadFile(path)
	require.That(t, string(want) == string(raw), "preview diverged from native file projection")
	after, _ := os.ReadFile(path)
	require.That(t, string(after) == contents, "preview wrote to history")
}

func TestReadForkSourceChecksSelectedIdentity(t *testing.T) {
	path := writeSessionFixture(t, t.TempDir(), "fork-source", []byte(previewHeader))
	selected, err := os.Lstat(path)
	require.NoError(t, err)
	header, want, err := ReadPreview(path)
	require.NoError(t, err)
	got, err := ReadForkSource(path, header.ID, selected)
	require.NoError(t, err)
	require.That(t, string(got) == string(want), "fork and preview selected different history")
	if _, err = ReadForkSource(path, "wrong-id", selected); err == nil {
		t.Fatal("accepted a different session ID")
	}
	require.NoError(t, os.Rename(path, path+".old"))
	require.NoError(t, os.WriteFile(path, []byte(previewHeader), 0600))
	if _, err = ReadForkSource(path, header.ID, selected); err == nil {
		t.Fatal("accepted a replacement with the same session ID")
	}
}

func TestPreviewRejectsInvalidHeadersAndPaths(t *testing.T) {
	root := t.TempDir()
	reject := func(t *testing.T, path string) {
		t.Helper()
		if _, _, err := ReadPreview(path); err == nil {
			t.Errorf("ReadPreview accepted %q", path)
		}
		var state State
		if _, prepared, err := state.SnapshotPreparation().PrepareFile(path); err == nil || prepared != nil {
			t.Errorf("PrepareFile returned a snapshot or no error for %q", path)
		}
	}
	for name, contents := range map[string]string{
		"empty":             "",
		"malformed":         "not json\n",
		"missing-id":        `{"type":"session"}` + "\n",
		"wrong-type":        `{"type":"message","id":"not-header"}` + "\n",
		"unterminated-id":   `{"type":"session"}`,
		"unterminated-type": `{"type":"message","id":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			reject(t, writeSessionFixture(t, root, name, []byte(contents)))
		})
	}
	t.Run("missing", func(t *testing.T) { reject(t, filepath.Join(root, "missing")) })
	t.Run("directory", func(t *testing.T) { reject(t, root) })
	t.Run("symlink", func(t *testing.T) {
		target := writeSessionFixture(t, root, "valid", []byte(previewHeader))
		link := filepath.Join(root, "link.jsonl")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		reject(t, link)
	})
}
