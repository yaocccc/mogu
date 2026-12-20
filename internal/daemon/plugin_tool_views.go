package daemon

import (
	"sync/atomic"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
)

// Compile during setup, but only expose the complete set of templates once
// the manager commits its staged VMs. Readers never need a plugin lock.
func bindToolViews(m *plugin.Manager, dst *atomic.Pointer[toolview.Registry]) {
	m.SetToolViewHost(func(id, kind string, raw []byte) (plugin.ToolView, error) {
		switch kind {
		case "summary":
			return toolview.CompileSummary(id, raw)
		case "usage":
			return toolview.CompileUsage(id, raw)
		case "transcript":
			return toolview.CompileTranscript(id, raw)
		default:
			return toolview.Compile(id, raw)
		}
	}, func(views []plugin.ToolView) {
		if len(views) == 0 {
			dst.Store(nil)
			return
		}
		templates := make([]*toolview.Template, len(views))
		for i, v := range views {
			// Only the validator above can produce these declarations.
			templates[i] = v.(*toolview.Template)
		}
		dst.Store(toolview.WithDefaults(templates...))
	})
}
