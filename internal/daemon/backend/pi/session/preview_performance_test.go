package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

const previewHeader = `{"type":"session","id":"preview","cwd":"/project"}` + "\n"

func TestPrepareFileMatchesEnvelopePreview(t *testing.T) {
	cases := map[string]string{
		"empty": "",
		"branch-and-metadata": strings.Join([]string{
			`{"type":"session_info","id":"name","name":"Saved name","parentId":null}`,
			`{"type":"message","id":"u","parentId":"name","message":{"role":"user","content":[{"type":"text","text":"before\n\nafter <tag>"},{"type":"image","data":"YWJj","mimeType":"image/png"}]}}`,
			`{"type":"message","id":"unused","parentId":"u","message":{"role":"assistant","content":"wrong branch"}}`,
			`{"type":"message","id":"call","parentId":"u","message":{"role":"assistant","content":[{"type":"thinking","thinking":"reason"},{"type":"toolCall","id":"t","name":"read","arguments":{"path":"x"}}]}}`,
			`{"type":"message","id":"result","parentId":"call","message":{"role":"toolResult","toolCallId":"t","toolName":"read","content":[{"type":"text","text":"result\n\nend"}],"details": { "unknown": [1, {"preserved":true}] }}}`,
			`{"type":"custom","id":"metadata","parentId":"result","customType":"future-extension","data": { "nested": ["kept"] }}`,
			`{"type":"compaction","id":"compact","parentId":"metadata","summary":"summary"}`,
			`{"type":"branch_summary","id":"branch","parentId":"compact","summary":"branch summary"}`,
			`{"type":"session","id":"ignored-header","parentId":42}`,
		}, "\n") + "\n",
		"truncated-tail":      `{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"saved"}}` + "\n" + `{"type":"message","id":"unfinished"`,
		"complete-no-newline": `{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"saved"}}`,
		"whitespace":          "\n \t\nnull\n",
	}
	for name, records := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "history.jsonl")
			contents := []byte(previewHeader + records)
			require.NoError(t, os.WriteFile(path, contents, 0600))
			base := State{File: path, ID: "existing", Busy: true, Steering: []string{"retained"}}
			header, raw, err := readPreview(path, "", nil)
			require.NoError(t, err)
			old, err := base.SnapshotPreparation().Prepare(nil, raw, nil)
			require.NoError(t, err)
			gotHeader, got, err := base.SnapshotPreparation().PrepareFile(path)
			require.NoError(t, err)
			require.That(t, reflect.DeepEqual(gotHeader, header), "header changed")
			oldState, newState := base, base
			oldState.ApplySnapshot(old)
			newState.ApplySnapshot(got)
			// Native previews now derive persisted usage; the old history-only
			// envelope has no stats endpoint. History and live fields must still
			// match exactly. Metadata totals are covered by preview_metadata_test.
			oldState.Stats = newState.Stats
			a, _ := json.Marshal(oldState)
			b, _ := json.Marshal(newState)
			require.Thatf(t, string(a) == string(b), "projected state differs:\nold=%s\nnew=%s", a, b)
			a, _ = json.Marshal(old.path)
			b, _ = json.Marshal(got.path)
			require.That(t, string(a) == string(b) && old.state.leaf == got.state.leaf && reflect.DeepEqual(old.state.pathIDs, got.state.pathIDs), "active branch or metadata changed")
			require.That(t, len(old.state.records) == len(got.state.records), "record count changed")
			for i, r := range old.state.records {
				require.That(t, r.key == got.state.records[i].key, "stable message key changed")
			}
			after, err := os.ReadFile(path)
			require.That(t, err == nil && string(after) == string(contents), "preview changed file")
			// Applying the reusable prepared result must detach mutable owner state.
			newState.aliases["local"] = "local"
			newState.pathIDs["local"] = true
			var other State
			other.ApplySnapshot(got)
			require.That(t, other.aliases["local"] == "" && !other.pathIDs["local"], "prepared result leaked owner mutations")
		})
	}
}

func TestPrepareFileRejectsInvalidHistory(t *testing.T) {
	for name, contents := range map[string]string{
		"malformed-record":   previewHeader + `{"type":"message","id":"x",broken}`,
		"newline-truncation": previewHeader + `{"type":"message","id":"x"` + "\n",
		"invalid-schema":     previewHeader + `{"type":"message","id":"x","parentId":12,"message":{}}`,
		"duplicate":          previewHeader + "{\"type\":\"message\",\"id\":\"x\"}\n{\"type\":\"message\",\"id\":\"x\"}\n",
		"missing-parent":     previewHeader + `{"type":"message","id":"x","parentId":"missing","message":{"role":"user","content":"x"}}`,
		"cycle":              previewHeader + `{"type":"message","id":"x","parentId":"x","message":{"role":"user","content":"x"}}`,
		"malformed-message":  previewHeader + `{"type":"message","id":"x","message":12}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "history.jsonl")
			require.NoError(t, os.WriteFile(path, []byte(contents), 0600))
			var s State
			if _, prepared, err := s.SnapshotPreparation().PrepareFile(path); err == nil || prepared != nil {
				t.Fatal("invalid file yielded a snapshot")
			}
			if _, err := BlankSessionThinking(path); err == nil {
				t.Fatal("invalid file accepted at startup")
			}
		})
	}
}

func TestHistoryRecordLimit(t *testing.T) {
	require.Thatf(t, recordLimit == 256<<20 && scanRecordLimit == 64<<20, "unexpected history budgets: %d / %d", recordLimit, scanRecordLimit)
	// Exercise the exact boundary with small fragments, including a newline
	// arriving in a separate read after the last allowed byte.
	const limit = 1 << 20
	line := strings.Repeat("x", limit)
	for _, suffix := range []string{"", "\n"} {
		r := bufio.NewReader(strings.NewReader(line + suffix))
		got, err := readLine(r, nil, limit, false)
		require.Thatf(t, string(got) == line && !(suffix == "" && !errors.Is(err, io.EOF)) && !(suffix != "" && err != nil), "at limit: n=%d err=%v", len(got), err)
		r = bufio.NewReader(strings.NewReader(line + "x" + suffix))
		got, err = readLine(r, nil, limit, false)
		require.Thatf(t, got == nil && err != nil && strings.Contains(err.Error(), "record exceeds 1 MiB"), "over limit: n=%d err=%v", len(got), err)
	}
}

func TestPreviewDescriptorRejectsConcurrentChanges(t *testing.T) {
	for _, change := range []string{"append", "replace", "modified"} {
		t.Run(change, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "history.jsonl")
			require.NoError(t, os.WriteFile(path, []byte(previewHeader), 0600))
			_, f, _, opened, err := openPreview(path)
			require.NoError(t, err)
			defer f.Close()
			switch change {
			case "append":
				require.NoError(t, os.WriteFile(path, []byte(previewHeader+"\n"), 0600))
			case "replace":
				replacement := path + ".replacement"
				require.NoError(t, os.WriteFile(replacement, []byte(previewHeader), 0600))
				if err := os.Rename(replacement, path); err != nil {
					t.Skipf("cannot replace open file: %v", err)
				}
			case "modified":
				later := opened.ModTime().Add(time.Second)
				require.NoError(t, os.Chtimes(path, later, later))
			}
			if err := checkSessionFileVersion(path, opened); err == nil {
				t.Fatal("accepted changed file")
			}
		})
	}
}

func BenchmarkPrepareFileLargeHistory(b *testing.B) {
	path := filepath.Join(b.TempDir(), "large.jsonl")
	var file strings.Builder
	file.WriteString(previewHeader)
	text := strings.Repeat("historical content <tag>\n", 512)
	for i := 0; i < 800; i++ {
		parent := "null"
		if i > 0 {
			parent = fmt.Sprintf("%q", fmt.Sprintf("m%d", i-1))
		}
		body, _ := json.Marshal(map[string]any{"role": "user", "content": text})
		fmt.Fprintf(&file, "{\"type\":\"message\",\"id\":\"m%d\",\"parentId\":%s,\"message\":%s}\n", i, parent, body)
	}
	require.NoError(b, os.WriteFile(path, []byte(file.String()), 0600))
	b.Run("thinking", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := BlankSessionThinking(path)
			require.NoError(b, err)
		}
	})
	b.Run("unfinished", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _, err := branchFileEvidence(path)
			require.NoError(b, err)
		}
	})
	for _, mode := range []string{"envelope", "native"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(file.Len()))
			for i := 0; i < b.N; i++ {
				var state State
				var prepared *PreparedSnapshot
				var err error
				if mode == "native" {
					_, prepared, err = state.SnapshotPreparation().PrepareFile(path)
				} else {
					var raw json.RawMessage
					_, raw, err = readPreview(path, "", nil)
					if err == nil {
						prepared, err = state.SnapshotPreparation().Prepare(nil, raw, nil)
					}
				}
				require.NoError(b, err)
				state.ApplySnapshot(prepared)
				require.That(b, state.MessageCount == 800, "lost history")
			}
		})
	}
}
