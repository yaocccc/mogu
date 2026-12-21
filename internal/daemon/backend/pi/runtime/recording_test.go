package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/require"
)

func TestRecordingRevokedDuringDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Client{writes: make(chan *writeRequest, 2), pending: make(map[string]pendingCall)}
		checked, ok := any(c).(interface {
			CallExtensionChecked(context.Context, string, any, func(context.Context) error) (json.RawMessage, error)
		})
		require.That(t, ok, "bridge has no dispatch-time authorization check")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		denied := errors.New("revoked")
		granted, checks := true, 0
		done := make(chan error, 1)
		go func() {
			_, err := checked.CallExtensionChecked(ctx, "audit.transcript", nil, func(context.Context) error {
				checks++
				if !granted {
					return denied
				}
				return nil
			})
			done <- err
		}()
		synctest.Wait()
		require.That(t, len(c.writes) == 1)
		w := <-c.writes
		var cmd struct{ ID, Type string }
		require.NoError(t, json.Unmarshal(w.data, &cmd))
		require.That(t, cmd.Type == "get_commands" && cmd.ID != "")
		w.result <- nil
		synctest.Wait()
		granted = false
		c.handleFrame(fmt.Appendf(nil, `{"type":"response","id":%q,"success":true,"data":{"commands":[{"name":"pi-ui-rpc","source":"extension"}]}}`, cmd.ID))
		synctest.Wait()
		require.That(t, len(c.writes) == 0 && len(done) == 1, "revocation did not stop the prompt")
		require.That(t, errors.Is(<-done, denied) && checks == 1 && len(c.extensionPending) == 0)
	})
}
