package store_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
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

func seedStoreConversations(b *testing.B, count int) (*store.Store, store.Scope, []driver.TitleRequest) {
	b.Helper()
	root := filepath.Join(b.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(b, err)

	sdb := createSummariesDBForBench(b, root)
	tx, err := sdb.Begin()
	require.NoError(b, err)

	reqs := make([]driver.TitleRequest, 0, count)
	for i := range count {
		id := fmt.Sprintf("conv-%04d", i)
		cwd := fmt.Sprintf("/work/project-%02d", i%10)
		db := createConvDBForBench(b, root, id, cwd, 17)
		_, err = db.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (0, 14, 3, ?)`,
			makeUserStep(fmt.Sprintf("user prompt for session %d", i)))
		require.NoError(b, err)
		require.NoError(b, db.Close())

		title := fmt.Sprintf("Session Title %d", i)
		if i%4 == 0 {
			title = "" // force first-prompt fallback for 25% of rows
		}
		_, err = tx.Exec(
			`INSERT INTO conversation_summaries(conversation_id, title, preview, last_modified_time, workspace_uris, source, parent_conversation_id, not_fully_idle)
			 VALUES (?, ?, ?, ?, ?, '17', '', 0)`,
			id, title, fmt.Sprintf("latest preview %d", i), int64(1700000000000+i*1000), fmt.Sprintf(`["file://%s"]`, cwd),
		)
		require.NoError(b, err)
		key, err := sc.Key(id)
		require.NoError(b, err)
		reqs = append(reqs, driver.TitleRequest{Key: key, CWD: cwd, Modified: int64(1700000000000 + i*1000)})
	}
	// Add 20 desktop/subagent rows to mirror real mixed summaries.
	for i := range 20 {
		id := fmt.Sprintf("sub-%04d", i)
		db := createConvDBForBench(b, root, id, "/work/project-00", 17)
		require.NoError(b, db.Close())
		_, err = tx.Exec(
			`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, parent_conversation_id, not_fully_idle)
			 VALUES (?, 'Subagent', '["file:///work/project-00"]', '17', 'conv-0000', 0)`, id)
		require.NoError(b, err)
	}
	require.NoError(b, tx.Commit())
	require.NoError(b, sdb.Close())
	return store.New(sc), sc, reqs
}

func createConvDBForBench(b *testing.B, root, id, cwd string, source int) *sql.DB {
	b.Helper()
	dir := filepath.Join(root, "conversations")
	require.NoError(b, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, id+".db")
	db, err := sql.Open("sqlite", path)
	require.NoError(b, err)
	_, err = db.Exec(`
		CREATE TABLE trajectory_meta (trajectory_id text PRIMARY KEY, cascade_id text, trajectory_type integer, source integer);
		CREATE TABLE trajectory_metadata_blob (id text PRIMARY KEY, data blob);
		CREATE TABLE steps (idx integer PRIMARY KEY, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, has_subtrajectory numeric NOT NULL DEFAULT false, metadata blob, error_details blob, permissions blob, task_details blob, render_info blob, step_payload blob, step_format integer NOT NULL DEFAULT 0);
	`)
	require.NoError(b, err)
	_, err = db.Exec(`INSERT INTO trajectory_meta VALUES ('traj-1', ?, 4, ?)`, id, source)
	require.NoError(b, err)
	if cwd != "" {
		_, err = db.Exec(`INSERT INTO trajectory_metadata_blob VALUES ('main', ?)`, []byte(makeMetaBlob("file://"+cwd)))
		require.NoError(b, err)
	}
	return db
}

func createSummariesDBForBench(b *testing.B, root string) *sql.DB {
	b.Helper()
	require.NoError(b, os.MkdirAll(root, 0o700))
	db, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	require.NoError(b, err)
	_, err = db.Exec(`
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
	require.NoError(b, err)
	return db
}

func seedLongConversation(b *testing.B, turns int, imgEvery int, imgBytes int) (*store.Store, driver.NativeKey, string) {
	b.Helper()
	root := filepath.Join(b.TempDir(), "antigravity-cli")
	sc, err := store.NewScope(root)
	require.NoError(b, err)
	convID := "conv-long"
	cwd := "/work/long"
	db := createConvDBForBench(b, root, convID, cwd, 17)

	// Synthesize a valid PNG header + padded payload of imgBytes.
	var rawPNG []byte
	if imgEvery > 0 && imgBytes > 0 {
		rawPNG = make([]byte, max(imgBytes, 16))
		copy(rawPNG, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
		for i := 8; i < len(rawPNG); i++ {
			rawPNG[i] = byte(i)
		}
		require.NoError(b, os.MkdirAll(filepath.Join(sc.Root(), "brain", convID, ".user_uploaded"), 0o700))
	}

	toolArgs, _ := json.Marshal(map[string]any{
		"Path":      "/work/long/internal/service/handler.go",
		"StartLine": 1,
		"EndLine":   200,
		"Content":   strings.Repeat("func process(x int) int { return x + 1 }\n", 64),
	})
	toolOut := "Created At: 2026-12-26T00:00:00Z\nCompleted At: 2026-12-26T00:00:01Z\n" +
		strings.Repeat("line output data without control characters 0123456789\n", 128)
	thinkText := strings.Repeat("Analyzing architecture and checking invariants carefully. ", 32)
	answerText := strings.Repeat("Here is the detailed analysis and concrete implementation step.\n", 48)

	tx, err := db.Begin()
	require.NoError(b, err)
	stepIdx := 0
	var lastRecordID string
	for t := range turns {
		var userPayload []byte
		if imgEvery > 0 && (t+1)%imgEvery == 0 {
			name := fmt.Sprintf("img_%03d.png", t)
			p := filepath.Join(sc.Root(), "brain", convID, ".user_uploaded", name)
			require.NoError(b, os.WriteFile(p, rawPNG, 0o600))
			userPayload = makeUserMediaStep(fmt.Sprintf("turn %d inspect screenshot", t), makeUserMediaEntry("image/png", p))
		} else {
			userPayload = makeUserStep(fmt.Sprintf("turn %d please inspect and update handler.go", t))
		}
		_, err = tx.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, 14, 3, ?)`, stepIdx, userPayload)
		require.NoError(b, err)
		stepIdx++

		callID := fmt.Sprintf("call-%d", t)
		_, err = tx.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, 15, 3, ?)`, stepIdx,
			makePlannerStep(thinkText, "", makeToolCallMeta(callID, "read_file", string(toolArgs))))
		require.NoError(b, err)
		stepIdx++

		_, err = tx.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, 132, 3, ?)`, stepIdx,
			makeToolStep(callID, "read_file", string(toolArgs), toolOut, 3))
		require.NoError(b, err)
		stepIdx++

		_, err = tx.Exec(`INSERT INTO steps(idx, step_type, status, step_payload) VALUES (?, 15, 3, ?)`, stepIdx,
			makePlannerStep("", answerText))
		require.NoError(b, err)
		if t == turns-2 {
			lastRecordID = fmt.Sprintf("step-%d-text", stepIdx)
		}
		stepIdx++
	}
	require.NoError(b, tx.Commit())
	require.NoError(b, db.Close())

	sdb := createSummariesDBForBench(b, root)
	_, err = sdb.Exec(
		`INSERT INTO conversation_summaries(conversation_id, title, workspace_uris, source, not_fully_idle)
		 VALUES (?, 'Long Bench Session', '["file:///work/long"]', '17', 0)`, convID)
	require.NoError(b, err)
	require.NoError(b, sdb.Close())

	key, err := sc.Key(convID)
	require.NoError(b, err)
	return store.New(sc), key, lastRecordID
}

func BenchmarkWalkMetadataCold200(b *testing.B) {
	st, _, _ := seedStoreConversations(b, 200)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		n := 0
		err := st.WalkMetadata(b.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
			n++
			return nil
		})
		require.NoError(b, err)
		require.That(b, n == 200, n)
	}
}

func BenchmarkWalkMetadataWarm200(b *testing.B) {
	st, _, _ := seedStoreConversations(b, 200)
	walk := st.NewMetadataWalk(nil)
	require.NoError(b, walk(b.Context(), func(driver.Metadata, int64, *driver.NativeKey) error { return nil }))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		n := 0
		err := walk(b.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
			n++
			return nil
		})
		require.NoError(b, err)
		require.That(b, n == 200, n)
	}
}

func BenchmarkReadTitlesBatch20(b *testing.B) {
	st, _, reqs := seedStoreConversations(b, 100)
	batch := reqs[:20]
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		got := st.ReadTitles(b.Context(), batch)
		require.That(b, len(got) == 20, len(got))
	}
}

func BenchmarkReadTitlesAfterWalkBatch20(b *testing.B) {
	st, _, reqs := seedStoreConversations(b, 100)
	walk := st.NewMetadataWalk(nil)
	require.NoError(b, walk(b.Context(), func(driver.Metadata, int64, *driver.NativeKey) error { return nil }))
	batch := reqs[:20]
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		got := st.ReadTitles(b.Context(), batch)
		require.That(b, len(got) == 20, len(got))
	}
}

func BenchmarkReadProjectedSpanLong200Turns(b *testing.B) {
	st, key, _ := seedLongConversation(b, 200, 0, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		span, err := st.ReadProjectedSpan(b.Context(), key, driver.Span{}, session.TimelinePreparation())
		require.NoError(b, err)
		require.That(b, len(span.History.Records) == 400, len(span.History.Records))
	}
}

func BenchmarkReadProjectedSpanIncrementalTail200Turns(b *testing.B) {
	st, key, afterID := seedLongConversation(b, 200, 10, 1<<20)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		span, err := st.ReadProjectedSpan(b.Context(), key, driver.Span{After: afterID}, session.TimelinePreparation())
		require.NoError(b, err)
		require.That(b, len(span.History.Records) == 2, len(span.History.Records))
	}
}

func BenchmarkReadHistoryHandoff200TurnsWithImages(b *testing.B) {
	st, key, _ := seedLongConversation(b, 200, 10, 1<<20)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		hist, err := st.ReadHistory(b.Context(), key, driver.Span{})
		require.NoError(b, err)
		require.That(b, len(hist.Records) == 400, len(hist.Records))
	}
}

func BenchmarkReadProjectedSpanImages20x2MiB(b *testing.B) {
	st, key, _ := seedLongConversation(b, 60, 3, 2<<20)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		span, err := st.ReadProjectedSpan(b.Context(), key, driver.Span{}, session.TimelinePreparation())
		require.NoError(b, err)
		require.That(b, len(span.History.Records) == 120, len(span.History.Records))
	}
}

func BenchmarkReadProjectedSpanImages20x2MiBDeferred(b *testing.B) {
	st, key, _ := seedLongConversation(b, 60, 3, 2<<20)
	prep := session.TimelinePreparation().WithDeferLargeItems(256 << 10)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		span, err := st.ReadProjectedSpan(b.Context(), key, driver.Span{}, prep)
		require.NoError(b, err)
		require.That(b, len(span.History.Records) == 120 && len(span.DeferredItems) == 20, len(span.History.Records), len(span.DeferredItems))
	}
}

func BenchmarkSanitizeClean64K(b *testing.B) {
	text := strings.Repeat("The quick brown fox jumps over the lazy dog.\n", 1400)
	b.SetBytes(int64(len(text)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := store.Sanitize(text, 256<<10)
		if len(out) != len(text) {
			b.Fatal(len(out))
		}
	}
}

func BenchmarkSanitizeJSONClean16K(b *testing.B) {
	raw, _ := json.Marshal(map[string]any{
		"Path":    "/work/project/internal/service.go",
		"Content": strings.Repeat("func example(a, b int) int { return a + b }\n", 350),
	})
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := store.SanitizeJSON(raw, 64<<10)
		if !bytes.HasPrefix(out, []byte("{")) {
			b.Fatal("bad json")
		}
	}
}
