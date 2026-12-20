package daemon

import (
	"encoding/json"
	"weak"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/maputil"
)

// A registry replacement invalidates both the parsed rows and the bridge
// cursor, even if the new declaration uses the same method and UUID. A weak
// pointer identifies the generation without retaining unloaded templates.
type childReader struct {
	name, method string
	registry     weak.Pointer[toolview.Registry]
}

// Names belong to in-flight calls only. Final grants may outlive the run,
// but neither can cross a Pi writer or be recovered from session history.
type liveChildReports struct {
	client *rpc.Client
	writer *execution.Session
	epoch  uint64
	names  map[string]string
	grants map[string]map[int]*childGrant
}

func (r *liveChildReports) current(h *handle) bool {
	return r.client == h.client && r.writer == h.routes.writer && r.epoch == h.routes.epoch
}

type childGrant struct {
	method, name string
	recording    subsession.Transcript
}

func (r childReader) grant(d subsession.Transcript) childGrant {
	return childGrant{r.method, r.name, d}
}

func (h *handle) childViews() *toolview.Registry {
	if h.s == nil {
		return nil
	}
	return h.s.plugins.toolViews()
}

// Session payloads are immutable. Cache by byte identity without keeping
// superseded (potentially very large) reports alive.
type subsessionParent struct {
	childReader
	data  weak.Pointer[byte]
	size  int
	tasks []subsession.Task
}

func (h *handle) subsessionParent(r *toolview.Registry, name string, details json.RawMessage) subsessionParent {
	if len(details) == 0 || !r.HasChildren(h.itemDriver(), name) {
		return subsessionParent{}
	}
	generation := weak.Make(r)
	for _, e := range h.transcripts {
		p := e.parent
		if p.name == name && p.registry == generation && p.size == len(details) && p.data.Value() == &details[0] {
			return p
		}
	}
	p := subsessionParent{data: weak.Make(&details[0]), size: len(details)}
	p.name, p.registry = name, generation
	method, children := r.Children(h.itemDriver(), name, details)
	if method != "" {
		p.method = method
		for _, c := range children {
			p.tasks = append(p.tasks, subsession.RecordingTask(c.Index, c.Model, c.Active, c.Ref))
		}
	}
	return p
}

// Only the confirmed name can carry over to another event. Replace the
// entire set of grants from the current payload, including on missing details.
func (h *handle) observeChildCall(r *driver.ToolReport) {
	h.observeReport(&h.childReports, r)
}

func (h *handle) observeReport(live *liveChildReports, r *driver.ToolReport) {
	id, name := r.ToolID, r.ToolName
	if id == "" || h.client == nil && h.routes.writer == nil {
		return
	}
	if !live.current(h) {
		*live = liveChildReports{client: h.client, writer: h.routes.writer, epoch: h.routes.epoch}
	}
	views := h.childViews()
	if !r.Start && name == "" {
		name = live.names[id]
	}
	if r.End {
		delete(live.names, id)
	} else if r.Start || r.ToolName != "" {
		delete(live.names, id)
		// Bound even a stream of starts with no corresponding ends.
		if len(live.names) < 1024 && len(id) <= 4096 && views.HasChildren(h.itemDriver(), name) {
			maputil.Put(&live.names, id, name)
		}
	}
	previous := live.grants[id]
	delete(live.grants, id)
	if r.Start || name == "" {
		return
	}
	parent := h.subsessionParent(views, name, r.Details)
	var reported map[int]*childGrant
	for _, t := range parent.tasks {
		if t.Transcript != nil {
			value := parent.grant(*t.Transcript)
			grant := previous[t.Index]
			if grant == nil || *grant != value {
				grant = &value
			}
			maputil.Put(&reported, t.Index, grant)
		}
	}
	if len(reported) != 0 {
		maputil.Put(&live.grants, id, reported)
	}
}
