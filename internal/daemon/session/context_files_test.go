package session

import (
	"os"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestRecordedContextFileIntegrity(t *testing.T) {
	const first = `{"type":"session","id":"A"}
{"type":"message","id":"s","message":{"role":"system","toolsAdded":[{"name":"old"}]}}
{"type":"message","id":"u","parentId":"s","message":{"role":"user","content":"first"}}
`
	const second = `{"type":"session","id":"B"}
{"type":"message","id":"b","message":{"role":"system","toolsAdded":[{"name":"only_in_B"}]}}
{"type":"message","id":"v","parentId":"b","message":{"role":"user","content":"second"}}
{"type":"session_info","id":"n","parentId":"v","name":"second name"}
`
	const cut = `{"type":"message","id":"change","parentId":"u","message":{"role":"system","toolsRemoved":[{"name":"old"}`
	const complete = cut + `],"toolsAdded":[{"name":"new"}]}}`
	for _, mode := range []string{"ReadFile", "ReadPreview", "PrepareFile"} {
		for name, tail := range map[string]string{"cut": cut, "second": second} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				root := t.TempDir()
				path := writeSessionFixture(t, root, "A", []byte(first))
				var s State
				load := func(tail string) {
					t.Helper()
					require.NoError(t, os.WriteFile(path, []byte(first+tail), 0600))
					switch mode {
					case "ReadFile":
						raw, err := ReadFile(path)
						require.NoError(t, err)
						require.That(t, !strings.Contains(string(raw), "only_in_B"), "foreign declaration in file envelope")
						require.NoError(t, s.LoadEntries(raw))
					case "ReadPreview":
						h, raw, err := ReadPreview(path)
						require.NoError(t, err)
						require.That(t, h.ID == "A" && !strings.Contains(string(raw), "only_in_B"), "foreign declaration in preview envelope")
						p, err := s.SnapshotPreparation().Prepare(nil, raw, nil)
						require.NoError(t, err)
						s.ApplySnapshot(p)
					case "PrepareFile":
						h, p, err := s.SnapshotPreparation().PrepareFile(path)
						require.NoError(t, err)
						require.That(t, h.ID == "A")
						s.ApplySnapshot(p)
					}
					s.ID, s.File = "A", path
				}
				checkPrefix := func() {
					t.Helper()
					load(tail)
					require.That(t, s.RecordedContext() == nil && !s.entriesCache.replayOK, "incomplete history retained a trusted declaration")
					require.That(t, s.Leaf() == "u" && len(s.Items) == 1 && s.Items[0].Text == "first", "preview crossed the file boundary or lost the saved prefix")
				}
				checkPrefix() // Cold preview adopts the header after application.
				summary := onlySummary(t, root)
				require.That(t, summary.ID == "A" && summary.Name == "" && summary.FirstMessage == "first")
				load("")
				old := s.RecordedContext()
				require.That(t, old != nil && !old.Partial && len(old.Tools) == 1 && old.Tools[0].Name == "old")
				checkPrefix()  // Same saved entries and leaf, now with a warm cache.
				load(complete) // Valid JSON at EOF needs no trailing newline.
				got := s.RecordedContext()
				require.That(t, got != nil && !got.Partial && len(got.Tools) == 1 && got.Tools[0].Name == "new", "validated reread did not restore context")
			})
		}
	}
}

func TestRecordedContextRPCHeaderBoundary(t *testing.T) {
	const header = `{"type":"session","id":"A"},`
	const body = `{"type":"message","id":"s","message":{"role":"system","toolsAdded":[{"name":"old"}]}},
{"type":"message","id":"u","parentId":"s","message":{"role":"user","content":"first"}}`
	const other = `,{"type":"session","id":"B"},
{"type":"message","id":"b","message":{"role":"system","toolsAdded":[{"name":"foreign"}]}},
{"type":"message","id":"v","parentId":"b","message":{"role":"user","content":"second"}}`
	s := State{ID: "A"}
	for _, start := range []string{"", header} {
		raw := func(entries, leaf string) []byte {
			return []byte(`{"entries":[` + start + entries + `],"leafId":"` + leaf + `"}`)
		}
		require.NoError(t, s.LoadEntries(raw(body, "u")))
		old := s.RecordedContext()
		require.That(t, old != nil && len(old.Tools) == 1 && old.Tools[0].Name == "old")
		for _, leaf := range []string{"v", "u"} {
			p, err := s.SnapshotPreparation().Prepare(nil, raw(body+other, leaf), nil)
			require.NoError(t, err)
			require.That(t, p.HasEntries() && p.HistoryIncomplete())
			s.ApplySnapshot(p)
			require.That(t, s.Leaf() == "u" && len(s.Items) == 1 && s.Items[0].Text == "first" && s.RecordedContext() == nil)
		}
	}
	require.That(t, s.LoadEntries([]byte(`{"entries":[{"type":"session","id":"B"},`+body+`],"leafId":"u"}`)) != nil)
	require.That(t, s.Leaf() == "u" && s.Items[0].Text == "first")
	var cold State
	require.NoError(t, cold.LoadEntries([]byte(`{"entries":[`+header+body+`],"leafId":"u"}`)))
	cold.ID = "B"
	require.That(t, cold.RecordedContext() == nil)
	cold.ID = "A"
	require.That(t, cold.RecordedContext() != nil)
}

func TestRecordedContextFileIdentity(t *testing.T) {
	const body = `{"type":"message","id":"s","message":{"role":"system","toolsAdded":[{"name":"lookup"}]}}
{"type":"message","id":"u","parentId":"s","message":{"role":"user","content":"saved"}}`
	path := writeSessionFixture(t, t.TempDir(), "legacy", []byte(body))
	raw, err := ReadFile(path)
	require.NoError(t, err)
	var legacy State
	require.NoError(t, legacy.LoadEntries(raw))
	require.That(t, legacy.Leaf() == "u" && legacy.RecordedContext() == nil, "headerless file supplied declarations")

	require.NoError(t, os.WriteFile(path, []byte(previewHeader+body), 0600))
	for _, s := range []State{{ID: "other", File: path}, {ID: "preview", File: path + ".other"}} {
		_, p, err := s.SnapshotPreparation().PrepareFile(path)
		require.NoError(t, err)
		s.ApplySnapshot(p)
		require.That(t, s.Leaf() == "u" && s.RecordedContext() == nil, "preview supplied declarations to another owner")
	}
}
