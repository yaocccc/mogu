//go:build unix

package pi

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"strings"
	"testing"
)

func TestControllerNativeErrorBodyNotPublic(t *testing.T) {
	t.Setenv("MOGU_TEST_REJECT_ABORT", "1")
	_, b, _, ctx := reservedFixture(t)
	if err := b.Stop(ctx); err != driver.ErrUnavailable {
		t.Fatal("native rejection was not mapped to a public classification")
	}
	var run runEvents
	run.translate([]byte(`{"type":"agent_start"}`))
	for _, raw := range []string{`{"type":"extension_ui_request","method":"notify","notifyType":"error","message":"demo-credential"}`, `{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"demo-credential"}}`, `{"type":"agent_settled"}`} {
		e, ok := run.translate([]byte(raw))
		if ok {
			v, _ := json.Marshal(e)
			if strings.Contains(string(v), "demo-credential") {
				t.Fatal("error body forwarded")
			}
		}
	}
}
