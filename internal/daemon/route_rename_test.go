package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestNativeNamePreservesAlias(t *testing.T) {
	for _, parent := range []string{"", "parent"} {
		h, _ := pluginColdFixture(t, "")
		h.delegatedBy = parent
		require.NoError(t, h.s.index.Rename(t.Context(), h.logicalID, "review"))
		h.state.IndexName = "review"
		for _, name := range []string{"new", "review", ""} {
			require.That(t, h.applyNativeName(name), "native update lost", parent, name)
			meta := h.meta()
			require.That(t, meta.IndexName == "review" && meta.NativeName == name && meta.Title == "review", meta)
			row, err := h.s.index.Get(t.Context(), h.logicalID)
			require.That(t, err == nil && row.Name == "review", row, err)
		}
	}
}

func TestNativeNameWithoutAlias(t *testing.T) {
	h := newHandle(&Server{}, "", "")
	require.That(t, h.meta().Title == "", "an empty session must not have a placeholder title")
	h.state.Items = []view.Item{{Role: "user", Text: "first"}, {Role: "user", Text: "second"}}
	require.That(t, h.applyNativeName("native") && h.meta().Title == "native")
	require.That(t, !h.applyNativeName("native"), "unchanged native name republished")
	require.That(t, h.applyNativeName("") && h.meta().Title == "first")
}
