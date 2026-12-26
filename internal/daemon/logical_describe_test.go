package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Aliases come from configuration, not a persisted membership table: an
// enabled instance on the same native store reads a session whose recorded
// owner was renamed or disabled. The recorded owner still wins when it
// reads that store, and nothing changes who may write.
func TestDescribeRefDerivesAliasFromStore(t *testing.T) {
	t.Parallel()
	ref := catalog.NativeRef{Instance: "old", Availability: "available", Key: driver.NativeKey{Kind: "pi", Namespace: "/store", ID: "a"}}
	for name, c := range map[string]struct {
		ids                  []backendIdentity
		source, availability string
	}{
		"owner":           {[]backendIdentity{{"other", "pi", "/store"}, {"old", "pi", "/store"}}, "old", "available"},
		"renamed owner":   {[]backendIdentity{{"x", "codex", "/store"}, {"new", "pi", "/store"}, {"later", "pi", "/store"}}, "new", "available"},
		"owner moved":     {[]backendIdentity{{"old", "pi", "/elsewhere"}, {"new", "pi", "/store"}}, "new", "available"},
		"owner off store": {[]backendIdentity{{"old", "pi", "/elsewhere"}}, "old", "unavailable"},
		"disabled":        {[]backendIdentity{{"new", "pi", "/other"}}, "old", "disabled"},
		"no store":        {[]backendIdentity{{"new", "pi", ""}}, "old", "disabled"},
	} {
		source, availability := describeRef(ref, c.ids)
		require.That(t, source == c.source && availability == c.availability, name, source, availability)
	}
	source, availability := describeRef(catalog.NativeRef{}, nil)
	require.That(t, source == "" && availability == "history_unavailable", source, availability)
}
