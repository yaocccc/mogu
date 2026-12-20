package daemon

import (
	"path/filepath"
	"reflect"
	"time"

	"github.com/yaocccc/mogu/internal/view"
)

const startTimeout = 20 * time.Second

// requestGit refreshes Meta.Git outside the actor; only a change publishes.
func (h *handle) requestGit() {
	cwd := h.state.Cwd
	if !filepath.IsAbs(cwd) || h.s.ctx == nil {
		return
	}
	h.gitAsked++
	seq := h.gitAsked
	h.s.gitStatusFor(cwd, false, func(g *view.GitStatus) {
		// Don't block a shared query on this actor. post gives up on shutdown.
		go h.post(func() {
			// A later request never receives an older status: ignore
			// answers that arrive after a newer one was applied.
			if seq <= h.gitSeen || h.state.Cwd != cwd {
				return
			}
			h.gitSeen = seq
			if !reflect.DeepEqual(h.git, g) {
				h.git = g
				h.publish()
			}
		})
	})
}
