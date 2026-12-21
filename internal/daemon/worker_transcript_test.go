//go:build linux

package daemon_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A descriptor is data from a tool, not permission to start another read.
func TestPiWorkerDetailsDoNotGrantRecordingAccess(t *testing.T) {
	f, writer, reader, i := workerReaders(t)
	writer.snapshot(i.Session)
	writer.waitPiTurn(writer.turn(i, "/mogu-worker"))
	s := reader.snapshot(i.Session)
	item, ok := toolItem(s.Items, "worker")
	require.That(t, ok && item.HasResult && item.ToolID != "" && !s.Meta.Actions.WorkerTranscript, s.Meta.Actions)
	var details struct {
		Tasks []struct{ Transcript struct{ ID string } }
	}
	require.NoError(t, json.Unmarshal(item.Details, &details))
	require.That(t, len(details.Tasks) > 0 && details.Tasks[0].Transcript.ID != "")
	byID := proto.WorkerTranscriptParams{Session: i.Session, ID: details.Tasks[0].Transcript.ID, BindingEpoch: &s.Meta.BindingEpoch}
	byTool := proto.WorkerTranscriptParams{Session: i.Session, ToolID: item.ToolID, Task: new(0), BindingEpoch: &s.Meta.BindingEpoch}
	check := func(req proto.WorkerTranscriptParams, reason string) {
		t.Helper()
		var out proto.WorkerTranscript
		err := reader.wait(reader.send(proto.MethodSessionWorkerTranscript, req), &out)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == reason && len(out.Items) == 0, err, out)
	}
	check(byID, "read_only")
	check(byTool, "read_only")
	writer.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	check(byID, "read_only")
	// A stale file alias must still fail the membership check first.
	reassignPiOwner(t, f, i.LogicalID)
	check(byTool, "logical_session_required")
	_, inputs := (edgeFixture{fixture: f}).piCalls(t)
	require.That(t, starts(t, f.root) == 1 && slices.Equal(inputs, []string{"/mogu-worker"}), inputs)
}
