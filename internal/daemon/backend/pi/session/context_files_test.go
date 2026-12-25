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
	for _, mode := range []string{"LoadEntries", "ReadPreview", "PrepareFile"} {
		for name, tail := range map[string]string{"cut": cut, "second": second} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				root := t.TempDir()
				path := writeSessionFixture(t, root, "A", []byte(first))
				var s State
				load := func(tail string) *parsedBranch {
					t.Helper()
					require.NoError(t, os.WriteFile(path, []byte(first+tail), 0600))
					var parsed *parsedBranch
					switch mode {
					case "LoadEntries":
						raw, err := readEntriesFile(path)
						require.NoError(t, err)
						require.That(t, !strings.Contains(string(raw), "only_in_B"), "foreign declaration in file envelope")
						parsed, err = parsedSnapshot(raw, s.ID)
						require.NoError(t, err)
						s.loadParsedEntries(parsed)
					case "ReadPreview":
						h, raw, err := readPreview(path, "", nil)
						require.NoError(t, err)
						require.That(t, h.ID == "A" && !strings.Contains(string(raw), "only_in_B"), "foreign declaration in preview envelope")
						p, err := (SnapshotPreparation{}).Prepare(nil, raw, nil)
						require.NoError(t, err)
						parsed = p.parsed
						s.ApplySnapshot(p)
					case "PrepareFile":
						h, p, err := (SnapshotPreparation{}).PrepareFile(path)
						require.NoError(t, err)
						require.That(t, h.ID == "A")
						parsed = p.parsed
						s.ApplySnapshot(p)
					}
					s.ID, s.File = "A", path
					return parsed
				}
				checkPrefix := func() {
					t.Helper()
					parsed := load(tail)
					require.That(t, parsed.context == nil && !parsed.replayOK, "incomplete history retained a trusted declaration")
					require.That(t, s.leaf == "u" && len(s.Items) == 1 && s.Items[0].Text == "first", "preview crossed the file boundary or lost the saved prefix")
				}
				checkPrefix()
				summary := onlySummary(t, root)
				require.That(t, summary.ID == "A" && summary.Name == "" && summary.FirstMessage == "first")
				old := load("").context
				require.That(t, old != nil && !old.Partial && len(old.Tools) == 1 && old.Tools[0].Name == "old")
				checkPrefix()
				got := load(complete).context // Valid JSON at EOF needs no trailing newline.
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
		parsed, err := parsedSnapshot(raw(body, "u"), s.ID)
		require.NoError(t, err)
		s.loadParsedEntries(parsed)
		require.That(t, parsed.context != nil && len(parsed.context.Tools) == 1 && parsed.context.Tools[0].Name == "old")
		for _, leaf := range []string{"v", "u"} {
			p, err := (SnapshotPreparation{}).Prepare(nil, raw(body+other, leaf), nil)
			require.NoError(t, err)
			require.That(t, p.HasEntries() && p.parsed.gap && p.parsed.context == nil)
			s.ApplySnapshot(p)
			require.That(t, s.leaf == "u" && len(s.Items) == 1 && s.Items[0].Text == "first")
		}
	}
	require.That(t, s.LoadEntries([]byte(`{"entries":[{"type":"session","id":"B"},`+body+`],"leafId":"u"}`)) != nil)
	require.That(t, s.leaf == "u" && s.Items[0].Text == "first")
	_, err := parsedSnapshot([]byte(`{"entries":[`+header+body+`],"leafId":"u"}`), "B")
	require.That(t, err != nil)
	parsed, err := parsedSnapshot([]byte(`{"entries":[`+header+body+`],"leafId":"u"}`), "A")
	require.NoError(t, err)
	require.That(t, parsed.context != nil)
}
