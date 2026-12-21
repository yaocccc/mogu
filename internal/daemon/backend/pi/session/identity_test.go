package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	shared "github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

// Keep a valid inode, ID and digest so only the new suffix can prevent a write.
func movedMutationFixture(t *testing.T, suffix string) (*MutationFile, json.RawMessage) {
	t.Helper()
	source, snapshot := forkSource(t)
	file, err := InspectMutationFile(source, "original")
	require.NoError(t, err)
	file.path = filepath.Join(filepath.Dir(source), "source"+suffix)
	require.NoError(t, os.Rename(source, file.path))
	return file, snapshot
}

func TestNativeSessionRequiresExactSuffix(t *testing.T) {
	for _, suffix := range []string{".session", ".JSONL", ".jsonl.bak"} {
		t.Run(suffix, func(t *testing.T) {
			file, snapshot := movedMutationFixture(t, suffix)
			plan, err := PrepareFork("selected", snapshot)
			require.NoError(t, err)
			path := file.path
			selected := shared.SelectedMutationIdentity(path, file.info)
			reject := func(operation string, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), ".jsonl") {
					t.Errorf("%s: expected a suffix rejection, got %v", operation, err)
				}
			}
			_, err = InspectMutationFile(path, "original")
			reject("inspect", err)
			_, err = InspectSelectedMutationFile(path, "original", selected)
			reject("inspect selection", err)
			_, err = ReadHeader(path, "original")
			reject("origin", err)
			_, err = plan.PersistNumbered(t.TempDir(), path, "original", "/tmp", "Original")
			reject("fork", err)

			reject("rename", file.Rename("changed"))
			other, _ := movedMutationFixture(t, suffix)
			reject("delete", other.Delete())
			_, err = os.Lstat(other.path)
			require.NoError(t, err)
			entries, err := os.ReadDir(filepath.Dir(path))
			require.NoError(t, err)
			after, err := os.Lstat(path)
			require.NoError(t, err)
			if len(entries) != 1 || !shared.SameFileVersion(file.info, after) {
				t.Fatal("rejected operation changed the source or created a fork")
			}
		})
	}
}
