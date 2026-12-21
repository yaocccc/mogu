package pi

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRecordingError(t *testing.T) {
	for code, want := range map[string]string{
		"transcript-not-found":   subsession.ReasonMissing,
		"transcript-permission":  subsession.ReasonDenied,
		"invalid-transcript":     subsession.ReasonInvalid,
		"unavailable":            subsession.ReasonUnsupported,
		"transcript-read-failed": subsession.ReasonFailed,
	} {
		remote := &rpc.ExtensionError{Code: code, Message: "private"}
		err := recordingError(fmt.Errorf("private: %w", remote))
		require.That(t, subsession.Reason(err) == want && !strings.Contains(err.Error(), "private"), code, err)
	}
	require.That(t, subsession.Reason(recordingError(rpc.ErrExtensionUnavailable)) == subsession.ReasonUnsupported)
}

const (
	reportCall   = `"toolCallId":"x","toolName":"worker"`
	reportStart  = `{"type":"tool_execution_start",` + reportCall + `}`
	reportUpdate = `{"type":"tool_execution_update",` + reportCall + `,"partialResult":{"details":{"n":1}}}`
	reportEnd    = `{"type":"tool_execution_end",` + reportCall + `,"result":{"details":{"n":2}}}`
)

func TestPiToolReportOccurrence(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	start := translated(t, &r, strings.Replace(reportUpdate, "_update", "_start", 1))
	update := translated(t, &r, reportUpdate)
	end := translated(t, &r, reportEnd)
	for _, e := range []driver.Event{start, update, end} {
		require.That(t, e.Kind == driver.ToolUpdated && e.Live != nil && e.Report != nil &&
			e.Report.ToolID == "x" && e.Report.ToolName == "worker", e)
	}
	require.That(t, start.Report.Start && !start.Report.End && len(start.Report.Details) == 0)
	require.That(t, !update.Report.Start && !update.Report.End && string(update.Report.Details) == `{"n":1}`)
	require.That(t, !end.Report.Start && end.Report.End && string(end.Report.Details) == `{"n":2}`)
	for _, raw := range []string{reportUpdate, reportEnd} {
		e := translated(t, &r, raw)
		require.That(t, e.Report != nil && len(e.Report.Details) == 0, "late report", raw)
	}
	translated(t, &r, `{"type":"agent_settled"}`)
	_, ok := r.translate([]byte(reportUpdate))
	require.That(t, !ok)
	translated(t, &r, `{"type":"agent_start"}`)
	reuse := translated(t, &r, reportUpdate)
	require.That(t, reuse.Report != nil && string(reuse.Report.Details) == `{"n":1}`)
	restart := translated(t, &r, reportStart)
	require.That(t, restart.Report != nil && restart.Report.Start && len(restart.Report.Details) == 0)
}

func TestPiToolReportRevocation(t *testing.T) {
	const end = `{"type":"tool_execution_end",` + reportCall
	const result = `,"result":{"details":{"n":1}}}`
	for _, tc := range []struct {
		name, raw string
		only      bool
	}{
		{"missing", end + `}`, false},
		{"empty", end + `,"result":{}}`, false},
		{"outer", end + `,"isError":true` + result, false},
		{"inner", end + `,"isError":false,"result":{"isError":true,"details":{"n":1}}}`, false},
		{"aborted", end + `,"aborted":true` + result, false},
		{"id", end + `,"result":{"toolCallId":"y","details":{"n":1}}}`, false},
		{"name", strings.Replace(reportEnd, "worker", "other", 1), false},
		{"details", end + `,"result":{"details":{"pad":"` + strings.Repeat("x", pirpc.MaxToolDetails) + `"}}}`, false},
		{"malformed", end + `,"result":3}`, true},
		{"optional", end + `,"assistantMessageEvent":3` + result, true},
		{"envelope", end + `,"level":3` + result, true},
		{"invalidFlag", end + `,"aborted":3` + result, true},
		{"oversized", end + `,"pad":"` + strings.Repeat("x", maxLiveBytes) + `"` + result, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r runEvents
			translated(t, &r, `{"type":"agent_start"}`)
			translated(t, &r, reportUpdate)
			e, ok := r.translate([]byte(tc.raw))
			require.That(t, ok && e.Report != nil && e.Report.ToolID == "x" && e.Report.End && len(e.Report.Details) == 0, "missing revocation")
			if tc.only {
				require.That(t, e.Kind == driver.StateUpdated && e.State != nil && e.Live == nil && e.Display == nil)
			}
			late := translated(t, &r, reportUpdate)
			require.That(t, late.Report != nil && len(late.Report.Details) == 0, "ignored end reopened by update")
		})
	}
}

func TestPiToolReportProjection(t *testing.T) {
	var r runEvents
	translated(t, &r, `{"type":"agent_start"}`)
	translated(t, &r, reportStart)
	nested := translated(t, &r, strings.Replace(reportEnd, `"result":`, `"parentToolCallId":"x","result":`, 1))
	require.That(t, nested.Report == nil)
	unnamed := func(raw string) driver.Event {
		return translated(t, &r, strings.Replace(raw, `,"toolName":"worker"`, "", 1))
	}
	update := unnamed(reportUpdate)
	end := unnamed(reportEnd)
	require.That(t, update.Report != nil && string(update.Report.Details) == `{"n":1}`)
	require.That(t, end.Report != nil && end.Report.End && string(end.Report.Details) == `{"n":2}`)

	translated(t, &r, `{"type":"agent_start"}`)
	history := translated(t, &r, `{"type":"message_end","message":{"role":"toolResult",`+reportCall+`,"details":{"n":2}}}`)
	require.That(t, history.Report == nil)
	replay := translated(t, &r, reportEnd)
	require.That(t, replay.Report != nil && len(replay.Report.Details) == 0, "equal historical details are not a live result")

	translated(t, &r, `{"type":"agent_start"}`)
	failed := translated(t, &r, strings.Replace(reportUpdate, `"partialResult":`, `"isError":true,"partialResult":`, 1))
	end = translated(t, &r, reportEnd)
	require.That(t, failed.Report != nil && len(failed.Report.Details) == 0 && end.Report != nil && len(end.Report.Details) == 0, "failed card")
}
