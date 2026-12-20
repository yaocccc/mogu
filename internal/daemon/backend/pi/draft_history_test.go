//go:build unix

package pi

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDraftHistoryLeaf(t *testing.T) {
	const (
		root    = `{"type":"thinking_level_change","id":"r","parentId":null,"thinkingLevel":"high"}` + "\n"
		user    = `{"type":"message","id":"u","parentId":"r","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}` + "\n"
		setting = `{"type":"session_info","id":"s","parentId":"r","name":"draft"}` + "\n"
		child   = `{"type":"message","id":"c","parentId":"r","parentToolCallId":"tool","message":{"role":"user","content":"nested"}}` + "\n"
	)
	for _, tc := range []struct {
		name, body, leaf        string
		cold, selected, invalid bool
	}{
		{"user before settings sibling", root + user + setting, "u", false, true, false},
		{"settings before user sibling", root + setting + user, "s", true, false, false},
		{"user ancestor", root + user + strings.Replace(setting, `"r"`, `"u"`, 1), "s", true, true, false},
		{"child only", root + child + user, "c", true, false, false},
		{"missing leaf", root + user, "absent", true, false, true},
		{"empty leaf", root + user, "", true, false, true},
		{"header missing leaf", "", "absent", false, false, true},
		{"zero missing leaf", "", "absent", false, false, true},
		{"zero empty leaf", "", "", false, false, false},
		{"ambiguous sibling", root + user + strings.Replace(setting, `"parentId":`, `"parentId":null,"ParentID":`, 1), "u", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			data := fmt.Sprintf(`{"type":"session","version":3,"id":"seed-id","cwd":%q}`+"\n", f.cwd) + tc.body
			if strings.HasPrefix(tc.name, "zero") {
				data = ""
			}
			require.NoError(t, os.WriteFile(f.file, []byte(data), 0600))
			ctx := t.Context()
			_, cold, err := f.d.InspectDraft(ctx, f.k, f.cwd)
			require.That(t, cold == tc.cold && (err != nil) == (tc.name == "ambiguous sibling"), "disk tip", cold, err)
			// An active writer is present, but neither it nor its identity guard
			// has an RPC client. Selection must be proved from disk alone.
			guard := &identityGuard{disk: func() error { return nil }}
			f.d.active.Store(f.k, &liveBinding{
				binding: newBinding(nil, driver.Source{Key: f.k}, guard.check),
				d:       f.d, cwd: f.cwd, guard: guard,
			})
			m, ready, err := f.d.InspectDraftLeaf(ctx, f.k, f.cwd, tc.leaf)
			require.That(t, ready == tc.selected && (err != nil) == tc.invalid && (err != nil || m.Key == f.k && m.CWD == f.cwd), "selected leaf", tc.leaf, ready, err)
			got, err := os.ReadFile(f.file)
			require.That(t, err == nil && string(got) == data, "inspection changed history", err)
		})
	}
}
