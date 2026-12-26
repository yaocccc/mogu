//go:build unix

package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func piForker(t *testing.T, v any) driver.Forker {
	t.Helper()
	f, ok := v.(driver.Forker)
	require.Thatf(t, ok, "%T does not support native fork", v)
	return f
}

func forkReply(id, parent, reason string) any {
	return map[string]any{"type": "message", "id": id, "parentId": parent, "message": map[string]any{"role": "assistant", "content": "answer", "stopReason": reason}}
}

func forkSeed(t *testing.T) (*fixture, []any, driver.ForkRequest) {
	t.Helper()
	f := setup(t)
	faultPeer(t, f)
	mode(t, f, "normal")
	rows := []any{
		map[string]any{"type": "session", "version": 3, "id": f.k.ID, "cwd": f.cwd},
		rec("u1", "", "repeat"), forkReply("a1", "u1", "stop"),
		map[string]any{"type": "custom", "id": "m", "parentId": "a1", "data": "keep"},
		rec("u2", "m", "repeat"), forkReply("a2", "u2", "stop"),
	}
	write(t, f.file, rows...)
	h, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{})
	require.NoError(t, err)
	require.That(t, h.Through == "a2" && h.Fingerprint != "", h)
	return f, rows, driver.ForkRequest{Key: f.k, CWD: f.cwd, Entry: "u2", Name: "[2]Source", Displayed: driver.Span{Through: h.Through, Fingerprint: h.Fingerprint}}
}

func forkFiles(t *testing.T, f *fixture, n int) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(f.file), "*.jsonl"))
	require.Thatf(t, err == nil && len(files) == n, "native files %v, want %d: %v", files, n, err)
}

func forkRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return raw
}

func checkForkFile(t *testing.T, f *fixture, result driver.ForkResult, before []byte) {
	t.Helper()
	forkFiles(t, f, 2)
	require.That(t, bytes.Equal(before, forkRead(t, f.file)), "source changed")
	k := result.Metadata.Key
	_, rel, ok := SplitLocator(k)
	require.That(t, ok && k.ID != "" && k.ID != f.k.ID && result.Metadata.CWD == f.cwd && result.Name == "[3]Source" && result.Turn == 2, result)
	path := filepath.Join(f.d.root, rel)
	parent, err := os.Stat(f.file)
	require.NoError(t, err)
	child, err := os.Stat(path)
	require.NoError(t, err)
	require.That(t, !os.SameFile(parent, child) && child.Mode().Perm() == 0600, "child not private and independent")
	require.NoError(t, f.d.ProbeMetadata(t.Context(), k))
	lines := bytes.Split(bytes.TrimSpace(forkRead(t, path)), []byte("\n"))
	require.That(t, len(lines) == 7, "unexpected child length", len(lines))
	var header struct {
		session.Header
		Version int
	}
	require.NoError(t, json.Unmarshal(lines[0], &header))
	want := session.ForkProvenance{Version: 1, SourceID: f.k.ID, UserEntryID: "u2", CutoffEntryID: "a2", Turn: 2}
	require.That(t, header.Version == 3 && header.Type == "session" && header.ID == k.ID && header.Cwd == f.cwd && header.ParentSession == f.file && header.Fork != nil && *header.Fork == want, header)
	for i, row := range bytes.Split(before, []byte("\n"))[1:6] {
		var compact bytes.Buffer
		require.NoError(t, json.Compact(&compact, lines[i+1]))
		require.That(t, bytes.Equal(compact.Bytes(), row), "wrong prefix record", i)
	}
	var name struct{ Type, ParentID, Name string }
	require.NoError(t, json.Unmarshal(lines[6], &name))
	require.That(t, name.Type == "session_info" && name.ParentID == "a2" && name.Name == result.Name, name)
}

func TestPiForkCold(t *testing.T) {
	t.Parallel()
	f, rows, req := forkSeed(t)
	write(t, f.file, append(rows, rec("later", "a2", "repeat"))...)
	before := forkRead(t, f.file)
	calls := 0
	req.Validate = func(ctx context.Context, latest bool) error {
		calls++
		forkFiles(t, f, 1)
		require.That(t, !latest, "later user not recognized")
		return ctx.Err()
	}
	res, err := piForker(t, f.d).Fork(t.Context(), req)
	require.NoError(t, err)
	require.That(t, calls == 1, calls)
	checkForkFile(t, f, res, before)
	_, err = os.Stat(filepath.Join(f.root, "fault-wire"))
	require.That(t, errors.Is(err, os.ErrNotExist), "cold fork contacted Pi")
}

func TestPiForkFinalValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"busy", "replace", "header-drift", "prefix-drift", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			f, rows, req := forkSeed(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls, want := 0, driver.ErrForkBusyTurn
			req.Validate = func(_ context.Context, latest bool) error {
				calls++
				forkFiles(t, f, 1)
				require.That(t, latest, "last user misclassified")
				switch tc {
				case "replace":
					want = driver.ErrHistory
					write(t, f.file+".new", rows...)
					require.NoError(t, os.Rename(f.file+".new", f.file))
				case "header-drift", "prefix-drift":
					want = driver.ErrHistory
					st, err := os.Stat(f.file)
					require.NoError(t, err)
					if tc == "header-drift" {
						rows[0].(map[string]any)["cwd"] = f.cwd + "x"
						rows[3].(map[string]any)["data"] = "new"
					} else {
						rows[3].(map[string]any)["data"] = "edit"
					}
					write(t, f.file, rows...)
					require.NoError(t, os.Chtimes(f.file, st.ModTime(), st.ModTime()))
				case "cancel":
					want = context.Canceled
					cancel()
				default:
					return want
				}
				return nil
			}
			res, err := piForker(t, f.d).Fork(ctx, req)
			require.That(t, calls == 1 && errors.Is(err, want) && res == (driver.ForkResult{}), calls, res, err)
			forkFiles(t, f, 1)
		})
	}
}

const ambiguousForkReply = `{"type":"message","id":"a2","parentId":"u2","message":{"role":"assistant","content":"answer","stopReason":"aborted","stopReason":"stop"}}`

func TestPiForkLatestIncomplete(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"aborted", ""} {
		t.Run("stop="+stop, func(t *testing.T) {
			f, rows, req := forkSeed(t)
			rows[5] = forkReply("a2", "u2", stop)
			write(t, f.file, rows...)
			before := forkRead(t, f.file)
			h, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{})
			require.NoError(t, err)
			req.Displayed = driver.Span{Through: h.Through, Fingerprint: h.Fingerprint}
			busy := true
			req.Validate = func(_ context.Context, latest bool) error {
				require.That(t, latest, "latest user not recognized")
				if busy {
					return driver.ErrForkBusyTurn
				}
				return nil
			}
			forker := piForker(t, f.d)
			res, err := forker.Fork(t.Context(), req)
			require.That(t, err == driver.ErrForkBusyTurn && res == (driver.ForkResult{}), res, err)
			forkFiles(t, f, 1)
			busy = false
			res, err = forker.Fork(t.Context(), req)
			require.NoError(t, err)
			checkForkFile(t, f, res, before)
		})
	}
}

func TestPiForkRejectsUnprovenSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"key", "cwd", "version", "cursor", "not-displayed", "no-leaf", "no-digest", "suffix", "no-actor", "sibling", "changed-metadata", "duplicate", "ambiguous-stop", "aborted", "pending-tool"} {
		t.Run(tc, func(t *testing.T) {
			f, rows, req := forkSeed(t)
			req.Validate = func(context.Context, bool) error { t.Fatal("unproven plan reached actor"); return nil }
			want := driver.ErrHistory
			switch tc {
			case "key":
				req.Key.ID = "unrelated"
			case "cwd":
				req.CWD = f.root
			case "version":
				rows[0].(map[string]any)["version"] = 2
			case "cursor":
				req.Entry = "a2"
			case "not-displayed":
				rows = append(rows, rec("u3", "a2", "repeat"), forkReply("a3", "u3", "stop"))
				req.Entry = "u3"
			case "no-leaf":
				req.Displayed.Through = ""
			case "no-digest":
				req.Displayed.Fingerprint = ""
			case "suffix":
				req.Displayed.After = "a1"
			case "no-actor":
				req.Validate = nil
			case "sibling":
				// Both replies remain readable; only the replacement is current.
				rows = append(rows, forkReply("other", "u2", "stop"))
			case "changed-metadata":
				rows[3].(map[string]any)["data"] = "edit"
			case "duplicate":
				rows = append(rows, rec("u1", "a2", "private-marker"))
			case "ambiguous-stop":
				rows[5] = json.RawMessage(ambiguousForkReply)
			case "aborted":
				want = driver.ErrForkIncompleteReply
				rows[5] = forkReply("a2", "u2", "aborted")
				rows = append(rows, rec("later", "a2", "repeat"))
			case "pending-tool":
				want = driver.ErrForkIncompleteReply
				rows[5].(map[string]any)["message"].(map[string]any)["content"] = []any{map[string]string{"type": "toolCall", "id": "pending"}}
				rows = append(rows, rec("later", "a2", "repeat"))
			}
			write(t, f.file, rows...)
			if tc == "ambiguous-stop" || want == driver.ErrForkIncompleteReply {
				h, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{})
				require.NoError(t, err)
				req.Displayed = driver.Span{Through: h.Through, Fingerprint: h.Fingerprint}
			}
			res, err := piForker(t, f.d).Fork(t.Context(), req)
			require.That(t, err == want && res == (driver.ForkResult{}), res, err)
			forkFiles(t, f, 1)
		})
	}
}

func TestPiForkLive(t *testing.T) {
	t.Parallel()
	f, rows, req := forkSeed(t)
	// A cold reader would see a different reply. The writer has already
	// started a later turn, none of which has reached the file yet.
	write(t, f.file, append(rows, forkReply("sibling", "u2", "stop"))...)
	before := forkRead(t, f.file)
	entries := append(rows[1:], rec("later", "a2", "repeat"), forkReply("partial", "later", ""))
	write(t, filepath.Join(f.root, "live-tree"), map[string]any{"entries": entries, "leafId": "partial"})
	b := f.resume(t, t.Context())
	defer b.Close()
	calls := 0
	req.Validate = func(_ context.Context, latest bool) error {
		calls++
		require.That(t, !latest, "unflushed next user not recognized")
		return nil
	}
	_, err := piForker(t, f.d).Fork(t.Context(), req)
	require.That(t, errors.Is(err, driver.ErrBusy), "cold fallback with a writer", err)
	res, err := piForker(t, b).Fork(t.Context(), req)
	require.NoError(t, err)
	require.That(t, calls == 1, calls)
	checkForkFile(t, f, res, before)
	wire := string(forkRead(t, filepath.Join(f.root, "fault-wire")))
	require.That(t, wire == "get_state\nget_state\nget_entries\nget_state\n", wire)
}

func TestPiForkLiveLatest(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"accepted", "closed"} {
		t.Run(tc, func(t *testing.T) {
			f, rows, req := forkSeed(t)
			write(t, filepath.Join(f.root, "live-tree"), map[string]any{"entries": rows[1:], "leafId": "a2"})
			before := forkRead(t, f.file)
			b := f.resume(t, t.Context())
			defer b.Close()
			calls := 0
			req.Validate = func(_ context.Context, latest bool) error {
				calls++
				require.That(t, latest, "latest user not recognized")
				if tc == "closed" {
					require.NoError(t, b.Close())
				}
				return nil
			}
			res, err := piForker(t, b).Fork(t.Context(), req)
			require.That(t, calls == 1, calls)
			if tc == "closed" {
				require.That(t, err != nil && !errors.Is(err, driver.ErrDeliveryUnknown) && res == (driver.ForkResult{}), res, err)
				forkFiles(t, f, 1)
				return
			}
			require.NoError(t, err)
			checkForkFile(t, f, res, before)
		})
	}
}

func TestPiForkLiveAppend(t *testing.T) {
	t.Parallel()
	f, rows, req := forkSeed(t)
	later := rec("later", "a2", "repeat")
	write(t, filepath.Join(f.root, "live-tree"), map[string]any{"entries": append(rows[1:], later), "leafId": "later"})
	b := f.resume(t, t.Context())
	defer b.Close()
	before, err := json.Marshal(later)
	require.NoError(t, err)
	want := append(forkRead(t, f.file), append(before, '\n')...)
	calls := 0
	req.Validate = func(_ context.Context, latest bool) error {
		calls++
		require.That(t, !latest, "later user ignored")
		out, err := os.OpenFile(f.file, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		require.NoError(t, json.NewEncoder(out).Encode(later))
		return out.Close()
	}
	res, err := piForker(t, b).Fork(t.Context(), req)
	require.NoError(t, err)
	require.That(t, calls == 1, calls)
	checkForkFile(t, f, res, want)
}

func TestPiForkLiveNeverFallsBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"absent", "sibling", "changed", "ambiguous-disk", "unflushed-reply", "identity"} {
		t.Run(tc, func(t *testing.T) {
			f, rows, req := forkSeed(t)
			req.Validate = func(context.Context, bool) error { t.Fatal("unverified tree reached actor"); return nil }
			entries := append([]any{}, rows[1:]...)
			tree := map[string]any{"leafId": "a2"}
			switch tc {
			case "absent":
				delete(tree, "leafId")
			case "sibling":
				sibling := forkReply("sibling", "u2", "stop")
				entries = append(entries, sibling)
				write(t, f.file, append(rows[:5:5], sibling, rows[5])...)
				tree["leafId"] = "sibling"
			case "changed":
				entries[2] = map[string]any{"type": "custom", "id": "m", "parentId": "a1", "data": "private-marker"}
			case "ambiguous-disk":
				// Decoding to a map would silently keep the final stop reason.
				rows[5] = json.RawMessage(ambiguousForkReply)
				write(t, f.file, rows...)
				h, err := f.d.ReadHistory(t.Context(), f.k, driver.Span{})
				require.NoError(t, err)
				req.Displayed = driver.Span{Through: h.Through, Fingerprint: h.Fingerprint}
			case "unflushed-reply":
				entries = append(entries, forkReply("unseen", "a2", "stop"))
				tree["leafId"] = "unseen"
			}
			tree["entries"] = entries
			write(t, filepath.Join(f.root, "live-tree"), tree)
			b := f.resume(t, t.Context())
			defer b.Close()
			want := 1
			if tc == "identity" {
				mode(t, f, "wrong-id")
				want = 0
			}
			res, err := piForker(t, b).Fork(t.Context(), req)
			require.That(t, err == driver.ErrHistory && res == (driver.ForkResult{}), res, err)
			forkFiles(t, f, 1)
			wire := string(forkRead(t, filepath.Join(f.root, "fault-wire")))
			require.That(t, strings.Count(wire, "get_entries\n") == want, wire)
		})
	}
}

// Interpose at the first cancellation check after the file becomes visible,
// without sleeping or racing a background filesystem watcher.
type forkReadbackFault struct {
	context.Context
	t      *testing.T
	f      *fixture
	marker string
	hit    bool
}

func (c *forkReadbackFault) Err() error {
	if !c.hit {
		files, err := filepath.Glob(filepath.Join(filepath.Dir(c.f.file), "*.jsonl"))
		require.NoError(c.t, err)
		for _, path := range files {
			if path != c.f.file {
				raw := forkRead(c.t, path)
				changed := bytes.Replace(raw, []byte(c.marker), []byte("private-marker"), 1)
				require.That(c.t, !bytes.Equal(raw, changed), "missing readback fixture", c.marker)
				require.NoError(c.t, os.WriteFile(path, changed, 0600))
				c.hit = true
			}
		}
	}
	return c.Context.Err()
}

func TestPiForkUnknownAfterPersistence(t *testing.T) {
	t.Parallel()
	for _, marker := range []string{"seed-id", "keep", "[3]Source"} {
		t.Run(marker, func(t *testing.T) {
			f, _, req := forkSeed(t)
			ctx := &forkReadbackFault{Context: t.Context(), t: t, f: f, marker: marker}
			calls := 0
			req.Validate = func(_ context.Context, latest bool) error {
				calls++
				require.That(t, latest, "latest user not recognized")
				return nil
			}
			res, err := piForker(t, f.d).Fork(ctx, req)
			require.That(t, ctx.hit && calls == 1 && res == (driver.ForkResult{}) && errors.Is(err, driver.ErrDeliveryUnknown) && !strings.Contains(err.Error(), "private-marker"), calls, res, err)
			forkFiles(t, f, 2)
		})
	}
}

type forkPreWriteCancel struct {
	context.Context
	cancel    context.CancelFunc
	armed     bool
	remaining int
	triggered bool
}

func (c *forkPreWriteCancel) Err() error {
	if c.armed && !c.triggered {
		c.remaining--
		if c.remaining == 0 {
			c.triggered = true
			c.cancel()
		}
	}
	return c.Context.Err()
}

func TestPiForkPreWriteFailureNotDeliveryUnknown(t *testing.T) {
	t.Parallel()
	t.Run("canceled-during-persist", func(t *testing.T) {
		f, _, req := forkSeed(t)
		base, cancel := context.WithCancel(t.Context())
		defer cancel()
		// After Validate: 1st Err() is verifyForkPrefix, 2nd is forkOwner,
		// 3rd fires inside PersistNumbered before any file creation.
		ctx := &forkPreWriteCancel{Context: base, cancel: cancel, remaining: 3}
		req.Validate = func(_ context.Context, _ bool) error {
			ctx.armed = true
			return nil
		}
		res, err := piForker(t, f.d).Fork(ctx, req)
		require.That(t, ctx.triggered && res == (driver.ForkResult{}) && errors.Is(err, context.Canceled) && !errors.Is(err, driver.ErrDeliveryUnknown), ctx.triggered, res, err)
		forkFiles(t, f, 1)
	})
	t.Run("unwritable-child-dir", func(t *testing.T) {
		f, _, req := forkSeed(t)
		dir := filepath.Dir(f.file)
		req.Validate = func(_ context.Context, _ bool) error {
			// Make target directory read-only so os.OpenFile fails pre-write.
			return os.Chmod(dir, 0500)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
		res, err := piForker(t, f.d).Fork(t.Context(), req)
		_ = os.Chmod(dir, 0700)
		require.That(t, res == (driver.ForkResult{}) && err != nil && !errors.Is(err, driver.ErrDeliveryUnknown), res, err)
		forkFiles(t, f, 1)
	})
	t.Run("transient-bad-sibling-still-forks", func(t *testing.T) {
		f, _, req := forkSeed(t)
		bad := filepath.Join(filepath.Dir(f.file), "unreadable.jsonl")
		require.NoError(t, os.WriteFile(bad, []byte("secret"), 0000))
		t.Cleanup(func() { _ = os.Chmod(bad, 0600) })
		req.Validate = func(_ context.Context, _ bool) error { return nil }
		res, err := piForker(t, f.d).Fork(t.Context(), req)
		require.NoError(t, err)
		require.That(t, res.Name == "[3]Source", res)
	})
}
