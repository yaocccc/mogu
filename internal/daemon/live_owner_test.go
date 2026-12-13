package daemon

import (
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

func TestOwnerOfDistinguishesUnconfirmedWriter(t *testing.T) {
	if got := ownerOf(rpc.SessionStatus{OwnerPID: 42, Reason: "another instance owns the session"}); got != "PID 42: another instance owns the session" {
		t.Fatalf("confirmed owner %q", got)
	}
	if got := ownerOf(rpc.SessionStatus{Uncertain: true, OwnerPID: 42, Reason: "signal: interrupt"}); got != "unconfirmed writer (recorded PID 42): signal: interrupt" {
		t.Fatalf("unconfirmed owner %q", got)
	}
}
