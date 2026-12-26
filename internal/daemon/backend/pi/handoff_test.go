package pi

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiHandoffDisclosure(t *testing.T) {
	t.Parallel()
	d := Driver{root: "fixture"}
	k := driver.NativeKey{Kind: "pi", Namespace: d.root}
	for _, tc := range []struct {
		role, text, want string
	}{
		{"user", "Keep the existing API.", "Keep the existing API."},
		{"assistant", "Tests pass.", "Tests pass."},
		{"toolResult", "test output", ""},
		{"user", "API_KEY = example", "API_KEY = [redacted]"},
		{"assistant", "ssh-ed25519 example", "ssh-ed25519 example"},
		{"user", "Secret follows", "Secret follows"},
		{"assistant", "```text\nfull output\n```", ""},
	} {
		rec := driver.Record{Role: tc.role, Text: tc.text}
		public := d.PublicRecord(k, rec)
		require.Thatf(t, public == (tc.role == "user" || tc.role == "assistant"), "wrong public role %s", tc.role)
		require.That(t, !d.PublicRecord(driver.NativeKey{Kind: "pi", Namespace: "other"}, rec), "disclosed another namespace")
		got, allowed, required, err := handoff.ExportText(tc.role, tc.text)
		require.Thatf(t, err == nil && got == tc.want && allowed == (tc.want != "") && required == (tc.role == "user"), "wrong disclosure for %s", tc.role)
	}
}
