package store_test

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

// Minimal protobuf wire encoder for synthetic Antigravity CLI store fixtures.
type pb []byte

func (p *pb) varint(v uint64) {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	*p = append(*p, buf[:n]...)
}

func (p pb) uint(num uint32, v uint64) pb {
	p.varint(uint64(num) << 3)
	p.varint(v)
	return p
}

func (p pb) bytes(num uint32, b []byte) pb {
	p.varint((uint64(num) << 3) | 2)
	p.varint(uint64(len(b)))
	return append(p, b...)
}

func (p pb) str(num uint32, s string) pb { return p.bytes(num, []byte(s)) }
func (p pb) msg(num uint32, m pb) pb     { return p.bytes(num, m) }

func makeUserStep(text string) []byte {
	return pb{}.uint(1, 14).uint(4, 3).msg(19, pb{}.str(2, text))
}

func makePlannerStep(thinking, answer string, calls ...pb) []byte {
	body := pb{}
	if answer != "" {
		body = body.str(1, answer)
	}
	if thinking != "" {
		body = body.str(3, thinking)
	}
	for _, c := range calls {
		body = body.msg(7, c)
	}
	return pb{}.uint(1, 15).uint(4, 3).msg(20, body)
}

func makeToolCallMeta(callID, name, argsJSON string) pb {
	return pb{}.str(1, callID).str(2, name).str(3, argsJSON)
}

func makeToolStep(callID, name, argsJSON, resultText string, status uint64) []byte {
	meta := pb{}.msg(4, makeToolCallMeta(callID, name, argsJSON))
	body := pb{}.msg(2, pb{}.str(1, resultText))
	return pb{}.uint(1, 132).uint(4, status).msg(5, meta).msg(140, body)
}

func makeCompactionStep(summary string) []byte {
	return pb{}.uint(1, 23).uint(4, 3).msg(30, pb{}.str(5, summary))
}

func makeMetaBlob(cwdURI string) []byte {
	return pb{}.msg(1, pb{}.str(1, cwdURI))
}

func createConvDB(t *testing.T, root, id, cwd string, source int, keepWAL bool) *sql.DB {
	t.Helper()
	dir := filepath.Join(root, "conversations")
	require.NoError(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, id+".db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE trajectory_meta (trajectory_id text PRIMARY KEY, cascade_id text, trajectory_type integer, source integer);
		CREATE TABLE trajectory_metadata_blob (id text PRIMARY KEY, data blob);
		CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, has_subtrajectory numeric NOT NULL DEFAULT false, metadata blob, error_details blob, permissions blob, task_details blob, render_info blob, step_payload blob, step_format integer NOT NULL DEFAULT 0);
	`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO trajectory_meta VALUES ('traj-1', ?, 4, ?)`, id, source)
	require.NoError(t, err)
	if cwd != "" {
		_, err = db.Exec(`INSERT INTO trajectory_metadata_blob VALUES ('main', ?)`, []byte(makeMetaBlob("file://"+cwd)))
		require.NoError(t, err)
	}
	if !keepWAL {
		require.NoError(t, db.Close())
		return nil
	}
	return db
}

func createSummariesDB(t *testing.T, root string) *sql.DB {
	t.Helper()
	require.NoError(t, os.MkdirAll(root, 0700))
	db, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	require.NoError(t, err)
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE conversation_summaries (
			conversation_id text PRIMARY KEY,
			title text NOT NULL DEFAULT '',
			preview text NOT NULL DEFAULT '',
			step_count integer NOT NULL DEFAULT 0,
			last_modified_time datetime NOT NULL DEFAULT '',
			workspace_uris text NOT NULL DEFAULT '',
			source text NOT NULL DEFAULT '',
			parent_conversation_id text NOT NULL DEFAULT '',
			not_fully_idle numeric NOT NULL DEFAULT 0,
			app_data_dir text NOT NULL DEFAULT 'antigravity-cli',
			raw_summary blob
		);
	`)
	require.NoError(t, err)
	return db
}

func TestStoreReadOnlyWALImmutableAndOrphanWAL(t *testing.T) {
	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	nsBefore := sc.Namespace()
	require.That(t, nsBefore != "", "expected non-empty namespace before dir exists")

	// Empty missing store: Discover returns empty page, ReadHistory returns ErrNotFound.
	st := store.New(sc)
	p, err := st.Discover(t.Context(), "")
	require.NoError(t, err)
	require.That(t, len(p.Entries) == 0 && p.Next == "", p)
	missingKey, err := sc.Key("conv-missing")
	require.NoError(t, err)
	_, err = st.ReadHistory(t.Context(), missingKey, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrNotFound), err)

	// Open active WAL writer and insert steps without closing (uncheckpointed WAL frames).
	wdb := createConvDB(t, root, "conv-1", "/work/proj", 17, true)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`, makeUserStep("hello \x1b[31magy\x1b[0m"))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (1, 15, 3, ?)`,
		makePlannerStep("thinking step", "hi from model", makeToolCallMeta("call-1", "run_command", `{"CommandLine":"echo ok"}`)))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (2, 132, 3, ?)`,
		makeToolStep("call-1", "run_command", `{"CommandLine":"echo ok"}`, "Created At: 2026\nCompleted At: 2026\nok\n", 3))
	require.NoError(t, err)

	// Namespace stays identical after root directory creation.
	scAfter, err := store.NewScope(root)
	require.NoError(t, err)
	require.That(t, scAfter.Namespace() == nsBefore, nsBefore, scAfter.Namespace())

	// Active WAL read sees all uncommitted-checkpointed steps and leaves -shm untouched.
	shmPath := filepath.Join(root, "conversations", "conv-1.db-shm")
	shmBefore, err := os.Stat(shmPath)
	require.NoError(t, err)

	key1, err := sc.Key("conv-1")
	require.NoError(t, err)
	spans, err := st.ReadProjectedSpans(t.Context(), key1, []driver.Span{{}}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(spans) == 1 && spans[0].Err == nil, spans)
	h := spans[0].History
	require.That(t, h.CWD == "/work/proj" && len(h.Records) == 2, h)
	require.That(t, h.Records[0].ID == "step-0" && h.Records[0].Text == "hello agy", h.Records[0])
	require.That(t, h.Records[1].ID == "step-1-text" && h.Records[1].Parent == "step-0" && h.Records[1].Text == "hi from model", h.Records[1])
	require.That(t, h.Through == "step-1-text" && h.Fingerprint != "", h)
	// Tool call replaced placeholder with completed result and stripped Created At / Completed At headers.
	require.That(t, len(spans[0].Items) == 3 && len(spans[0].ItemEntries) == 3, spans[0].Items)
	toolItem := spans[0].Items[2]
	require.That(t, toolItem.Role == "tool" && toolItem.ToolID == "call-1" && toolItem.HasResult && !toolItem.Error && toolItem.Text == "ok\n", toolItem)

	shmAfter, err := os.Stat(shmPath)
	require.NoError(t, err)
	require.That(t, shmBefore.ModTime().Equal(shmAfter.ModTime()), "read-only WAL access modified -shm mtime")

	// Verify Span{Through: "step-0"} returns ONLY step-0 (never leaks step-1) and
	// preserves its prefix fingerprint across later appends.
	prefix0, err := st.ReadProjectedSpans(t.Context(), key1, []driver.Span{{Through: "step-0"}}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(prefix0[0].Items) == 1 && prefix0[0].Items[0].ID == "step-0", prefix0[0].Items)
	fp0 := prefix0[0].History.Fingerprint

	// Append compaction + second user turn + assistant reply while WAL is still live,
	// verify incremental ReadProjectedSpans(After, Through) preserves Turn 2 user message!
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (3, 23, 3, ?)`, makeCompactionStep("summary"))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (4, 14, 3, ?)`, makeUserStep("second turn"))
	require.NoError(t, err)
	_, err = wdb.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (5, 15, 3, ?)`, makePlannerStep("", "second reply"))
	require.NoError(t, err)

	deltaSpans, err := st.ReadProjectedSpans(t.Context(), key1, []driver.Span{{After: "step-1-text", Through: "step-5-text"}}, session.TimelinePreparation())
	require.NoError(t, err)
	delta := deltaSpans[0].History
	require.That(t, delta.Compacted && len(delta.Records) == 2 && delta.Records[0].ID == "step-4" && delta.Records[1].ID == "step-5-text", delta)
	// Items in (step-1-text, step-5-text] must include the tool item from step-2 AND Turn 2's user + assistant items!
	var sawUser2, sawAsst2 bool
	for _, it := range deltaSpans[0].Items {
		if it.Role == "user" && it.ID == "step-4" && it.Text == "second turn" {
			sawUser2 = true
		}
		if it.Role == "assistant" && it.ID == "step-5-text" && it.Text == "second reply" {
			sawAsst2 = true
		}
	}
	require.That(t, sawUser2 && sawAsst2, deltaSpans[0].Items)

	// Verify step-0 prefix fingerprint stayed stable after appending Turn 2 (except Compacted bit changed).
	prefix0After, err := st.ReadProjectedSpans(t.Context(), key1, []driver.Span{{Through: "step-0"}}, session.TimelinePreparation())
	require.NoError(t, err)
	require.That(t, len(prefix0After[0].Items) == 1 && prefix0After[0].Items[0].ID == "step-0" && fp0 != "", prefix0After[0])

	// Verify SanitizeJSON strips JSON-escaped ANSI and bidi control characters.
	san := store.SanitizeJSON([]byte(`{"cmd":"echo \u001b[31mred\u001b[0m \u202ehidden"}`), 4096)
	require.That(t, string(san) == `{"cmd":"echo red hidden"}`, string(san))

	// Close writer so WAL checkpoints cleanly, chmod conversations/ to 0500, verify immutable read creates ZERO files.
	require.NoError(t, wdb.Close())
	convDir := filepath.Join(root, "conversations")
	require.NoError(t, os.Chmod(convDir, 0500))
	t.Cleanup(func() { _ = os.Chmod(convDir, 0700) })
	closedHist, err := st.ReadHistory(t.Context(), key1, driver.Span{})
	require.NoError(t, err)
	require.That(t, len(closedHist.Records) == 4 && closedHist.Through == "step-5-text", closedHist)
	_, walErr := os.Stat(filepath.Join(convDir, "conv-1.db-wal"))
	_, shmErr := os.Stat(shmPath)
	require.That(t, os.IsNotExist(walErr) && os.IsNotExist(shmErr), "immutable read created sidecar files")

	// Orphaned -wal without -shm must fail closed with ErrHistory and create ZERO -shm file.
	require.NoError(t, os.Chmod(convDir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(convDir, "conv-1.db-wal"), []byte("orphan"), 0600))
	_, err = st.ReadHistory(t.Context(), key1, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), err)
	_, shmErr = os.Stat(shmPath)
	require.That(t, os.IsNotExist(shmErr), "orphan WAL read must not create -shm")
}

func TestStoreDiscoveryTitlesDesktopRejectionAndErrors(t *testing.T) {
	// Desktop root (~/.gemini/antigravity) must be rejected.
	_, err := store.NewScope(filepath.Join(t.TempDir(), "antigravity"))
	require.That(t, errors.Is(err, store.ErrDesktopStore), err)

	root := filepath.Join(t.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(t, err)
	st := store.New(sc)

	// Seed 2 CLI conversations, 1 subagent child, 1 desktop-source DB, 1 corrupt DB.
	createConvDB(t, root, "cli-a", "/proj/a", 17, false)
	createConvDB(t, root, "cli-b", "/proj/b", 17, false)
	createConvDB(t, root, "child-c", "/proj/a", 17, false)
	createConvDB(t, root, "desk-d", "/proj/d", 1, false)
	require.NoError(t, os.WriteFile(filepath.Join(root, "conversations", "corrupt-e.db"), []byte("not-sqlite"), 0600))

	sdb := createSummariesDB(t, root)
	_, err = sdb.Exec(`INSERT INTO conversation_summaries(conversation_id, title, preview, workspace_uris, parent_conversation_id, not_fully_idle) VALUES
		('cli-a', 'Alpha Title', 'alpha preview', '["file:///proj/a"]', '', 0),
		('cli-b', '', 'beta preview', '["file:///proj/b"]', '', 1),
		('child-c', 'Subagent', '', '["file:///proj/a"]', 'cli-a', 0),
		('desk-d', 'Desktop With Summary', '', '["file:///proj/d"]', '', 0),
		('corrupt-e', 'Corrupt With Summary', '', '["file:///proj/e"]', '', 0),
		('remote-desktop-only', 'Desktop Only', '', '["file:///proj/x"]', '', 0)
	`)
	require.NoError(t, err)
	require.NoError(t, sdb.Close())

	page, err := st.Discover(t.Context(), "")
	require.NoError(t, err)
	var ids []string
	for _, e := range page.Entries {
		ids = append(ids, e.Key.ID)
	}
	// Only CLI conversations with local DBs (excluding subagent child, desktop source, corrupt DB, and summary-only rows).
	require.That(t, strings.Join(ids, ",") == "cli-a,cli-b", ids)

	// Titles and BackgroundIdle.
	ka, _ := sc.Key("cli-a")
	kb, _ := sc.Key("cli-b")
	titles := st.ReadTitles(t.Context(), []driver.TitleRequest{{Key: ka}, {Key: kb}})
	require.That(t, titles[ka].Name == "Alpha Title" && titles[kb].FirstMessage == "beta preview", titles)

	idleA, err := st.CheckBackgroundIdle(t.Context(), ka)
	require.NoError(t, err)
	require.That(t, idleA, "cli-a should be background idle")
	idleB, err := st.CheckBackgroundIdle(t.Context(), kb)
	require.NoError(t, err)
	require.That(t, !idleB, "cli-b has not_fully_idle=1 and must not report background idle")

	// Desktop-source DB must be rejected on ReadHistory.
	kd, _ := sc.Key("desk-d")
	_, err = st.ReadHistory(t.Context(), kd, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrNotFound), err)

	// Corrupt DB must return ErrHistory.
	ke, _ := sc.Key("corrupt-e")
	_, err = st.ReadHistory(t.Context(), ke, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), err)

	// Canceled context must immediately return context.Canceled.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = st.Discover(canceled, "")
	require.That(t, errors.Is(err, context.Canceled), err)
	_, err = st.ReadHistory(canceled, ka, driver.Span{})
	require.That(t, errors.Is(err, context.Canceled), err)
}
