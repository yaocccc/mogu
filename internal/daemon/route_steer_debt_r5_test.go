//go:build linux

package daemon_test

import (
	"slices"
	"strconv"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestControllerPiSteerDebtSingleTurnEndedR5(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_ACK", "started")
	e, m := controllerPi(t)
	daemon.InstallAcceptedWriteFailure(e.s)
	e.submit(m.Session, e.pi, "original", "/controller-hold", m.SelectionVersion, "accepted")
	pid, _ := e.piCalls(t)
	v := proto.SubmitParams{Session: m.Session, ExpectedSelectionVersion: &m.SelectionVersion, RouteID: e.pi, OperationID: "write-failure", Intent: "steer", Text: "steer once"}
	if err := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), nil); err == nil || err.Reason != "reconciliation_required" {
		t.Fatal("expected accepted write debt", err)
	}
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
	e.await(t, "original", "completed")
	e.await(t, "write-failure", "completed")
	if _, inputs := e.piCalls(t); !slices.Equal(inputs, []string{"/controller-hold", "steer once"}) {
		t.Fatal("ledger retry must not resend", inputs)
	}
}

func TestPiStartAfterAckBeforeReceiptRetry(t *testing.T) {
	e, m := controllerPi(t)
	daemon.InstallAcceptedWriteFailure(e.s)
	v := localInput(m, e.pi, "write-failure", "/controller-late-start")
	if err := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), nil); err == nil || err.Reason != "reconciliation_required" {
		t.Fatal("expected unrecorded acceptance", err)
	}
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
		`{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"user","content":"once"}}`,
		`{"type":"message_end","message":{"role":"assistant","content":"done","stopReason":"stop"}}`,
		`{"type":"agent_settled"}`)
	e.await(t, v.OperationID, "completed")
	if _, inputs := e.piCalls(t); !slices.Equal(inputs, []string{v.Text}) {
		t.Fatal("receipt recovery resubmitted input", inputs)
	}
	if meta := e.w.snapshot(m.Session).Meta; meta.Busy || len(meta.PendingOperations) != 0 {
		t.Fatal("settled run retained", meta.PendingOperations)
	}
}
