package pi

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiNativeNotices(t *testing.T) {
	t.Parallel()
	var run runEvents
	for _, message := range []string{"demo:rpc:v1:private", "plugin:event:v2:{\"sensitive\":true}"} {
		raw, err := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": message})
		require.NoError(t, err)
		_, ok := run.translate(raw)
		require.That(t, !ok, "machine notification published", message)
	}
	ev, ok := run.translate([]byte(`{"type":"extension_ui_request","method":"notify","message":"build: done","notifyType":"warning"}`))
	require.That(t, ok && ev.State != nil && ev.State.Panel != nil && ev.State.Panel.Kind == "notice" &&
		ev.State.Panel.Level == "warning" && ev.State.Panel.Text == "build: done", ev)
}

func TestPiDialogDisplay(t *testing.T) {
	t.Parallel()
	var run runEvents
	for _, public := range []string{
		`{"type":"extension_ui_request","id":"native","method":"confirm","title":"Run?","message":"Once","timeout":1000}`,
		`{"type":"extension_ui_request","id":"native","method":"select","title":"Choose","options":["two","one"]}`,
		`{"type":"extension_ui_request","id":"native","method":"input","title":"Name","placeholder":"","timeout":0}`,
		`{"type":"extension_ui_request","id":"native","method":"editor","title":"Edit","prefill":"first\nsecond"}`,
	} {
		raw := public[:len(public)-1] + `,"credentials":{"access":"secret"},"apiKey":"private","error":"hidden"}`
		ev, ok := run.translate([]byte(raw))
		require.That(t, ok && ev.Kind == driver.ApprovalRequested && ev.Dialog != nil, public)
		require.That(t, ev.ItemID == "native" && ev.Dialog.ID != "" && ev.Dialog.ID != ev.ItemID, ev.Dialog.ID)
		var got, want map[string]any
		require.NoError(t, json.Unmarshal(ev.Dialog.Display, &got))
		require.NoError(t, json.Unmarshal([]byte(public), &want))
		delete(want, "id") // private to the native answer
		require.That(t, reflect.DeepEqual(got, want), got, want)
	}
	for _, raw := range []string{
		`{"type":"extension_ui_request","id":"native","method":"custom","message":"secret"}`,
		`{"type":"extension_ui_request","method":"input","title":"missing id"}`,
	} {
		ev, _ := run.translate([]byte(raw))
		require.That(t, ev.Dialog == nil, "unsupported request exposed as a dialog")
	}
}
