package native

import (
	"encoding/json"
	"fmt"
)

// FileChange is the displayable part of a native patch. Keep the native path
// and diff verbatim, including for files that no longer exist on this host.
type FileChange struct {
	Path string     `json:"path"`
	Diff string     `json:"diff"`
	Kind changeKind `json:"kind"`
}

type changeKind struct {
	Type     string `json:"type,omitempty"`
	MovePath string `json:"move_path,omitempty"`
}

// A future variant of kind must not break a previously readable history.
// The live approval path still decodes the strict, typed FileChange shape.
func savedFileChanges(raw json.RawMessage) []FileChange {
	var rows []struct {
		Path, Diff string
		Kind       json.RawMessage
	}
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil
	}
	files := make([]FileChange, len(rows))
	for i, row := range rows {
		files[i].Path, files[i].Diff = row.Path, row.Diff
		var kind changeKind
		if len(row.Kind) > 0 && json.Unmarshal(row.Kind, &kind) == nil {
			files[i].Kind = kind
		}
	}
	return files
}

// FileResult projects both live updates and thread/read. Older clients still
// get [{path,diff,...}] plus a concise result if Codex emitted no output.
// Never forward an unknown status, change kind or extra native metadata.
// A zero preview budget selects full, paged history.
func FileResult(changes []FileChange, status, output string, budget int) (args, details json.RawMessage, text string) {
	type result struct {
		Status   string `json:"status"`
		Summary  bool   `json:"summary,omitempty"`
		Deferred bool   `json:"deferred,omitempty"`
	}
	r := result{Status: status}
	text = output
	var label string
	switch status {
	case "inProgress":
	case "completed":
		label = "Completed"
	case "declined":
		label = "Declined"
	case "failed":
		label = "Failed"
	case "interrupted":
		label = "Interrupted"
	default:
		r.Status = "unknown"
	}
	if label != "" && text == "" {
		r.Summary = true
		text = fmt.Sprintf("%s · %d files", label, len(changes))
		if len(changes) == 1 {
			text = label + " · 1 file"
		}
	}
	filtered := make([]FileChange, 0, min(len(changes), 32))
	var size int
	for _, c := range changes {
		switch c.Kind.Type {
		case "update":
		case "add", "delete":
			c.Kind.MovePath = ""
		default:
			c.Kind.Type, c.Kind.MovePath = "", ""
		}
		size += len(c.Path) + len(c.Diff) + len(c.Kind.MovePath)
		if budget > 0 && size > budget {
			r.Deferred = true
			break
		}
		filtered = append(filtered, c)
	}
	if !r.Deferred {
		args, _ = json.Marshal(filtered)
	}
	if r.Deferred || budget > 0 && len(args) > budget {
		// A large patch must not exhaust the binding's stream budget. Clear
		// any earlier preview until the paged, authoritative read arrives.
		args = json.RawMessage("[]")
		r.Deferred = true
	}
	details, _ = json.Marshal(r)
	return
}
