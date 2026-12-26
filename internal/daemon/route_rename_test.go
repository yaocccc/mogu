package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeNameReleasesAlias(t *testing.T) {
	t.Parallel()
	h, _ := pluginColdFixture(t, "")
	for _, name := range []string{"new", "same", ""} {
		require.NoError(t, h.s.index.Rename(t.Context(), h.logicalID, "same"))
		h.state.Name = "same"
		h.routes.aliased = true
		require.That(t, h.applyNativeName(name), "name event did not release alias", name)
		row, err := h.s.index.Get(t.Context(), h.logicalID)
		require.That(t, err == nil && row.Name == "" && !h.routes.aliased && h.state.Name == name, row, err)
		require.That(t, !h.applyNativeName(name), "unchanged native name republished")
	}
}
