//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestControllerPiPublicErrorsAreBodyFree(t *testing.T) {
	e, m := controllerPi(t)
	observer := recoveryPeer(t, e.fixture)
	_ = observer.snapshot(m.Session)
	observer.events = nil
	e.submit(m.Session, e.pi, "original", "/controller-hold", m.SelectionVersion, "accepted")
	if err := os.WriteFile(filepath.Join(e.root, "reject-abort"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	er := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session}), nil)
	if er == nil || strings.Contains(stringify(er), "fixture rejected") {
		t.Fatal("raw abort rejection escaped")
	}
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
		`{"type":"extension_ui_request","method":"notify","notifyType":"error","message":"auth: demo-credential"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ordinary reply"}],"stopReason":"error","errorMessage":"auth: demo-credential"}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "original", "failed")
	observer.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: "original"}, nil)
	for _, w := range []*wire{e.w, observer} {
		for _, f := range w.events {
			if f.Event == proto.EventSessionNotify && strings.Contains(string(f.Data), "demo-credential") {
				t.Fatal("native error escaped in session.notify")
			}
		}
	}
}
