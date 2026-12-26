package session

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

const previewHeader = `{"type":"session","id":"preview","cwd":"/project"}` + "\n"

func TestPreviewFileMetadataRejectsInvalidHistory(t *testing.T) {
	t.Parallel()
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
			if _, _, err := PreviewFileMetadata(path); err == nil {
				t.Fatal("invalid file yielded metadata")
			}
			if _, err := BlankSessionThinking(path); err == nil {
				t.Fatal("invalid file accepted at startup")
			}
		})
	}
}

func TestHistoryRecordLimit(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
