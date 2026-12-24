package proto

import (
	"errors"
	"fmt"
	"slices"

	"github.com/yaocccc/mogu/internal/view"
)

// ErrResync means the client must replace the snapshot by resubscribing.
var ErrResync = errors.New("patch does not apply; resubscribe")

// Apply a patch's absolute indices to a full snapshot or its loaded suffix.
// Invalid patches leave the snapshot unchanged; the caller must resubscribe.
func (s *Snapshot) Apply(p Patch) error {
	if p.WindowReset || p.Revision != s.Revision+1 {
		return fmt.Errorf("%w: patch requires a fresh snapshot", ErrResync)
	}
	if s.ItemBase < 0 {
		return fmt.Errorf("%w: invalid snapshot base", ErrResync)
	}
	keep := len(s.Items)
	var tail []view.Item
	if a := p.Items; a != nil {
		if a.Start < 0 || a.Start-s.ItemBase > keep {
			return fmt.Errorf("%w: invalid items patch start", ErrResync)
		}
		keep = max(0, a.Start-s.ItemBase)
		skip := max(0, s.ItemBase-a.Start)
		if skip > len(a.Items) {
			return fmt.Errorf("%w: patch truncates before the loaded window", ErrResync)
		}
		tail = a.Items[skip:]
	}
	// Validate before mutating the backing slice or metadata.
	for _, d := range p.Deltas {
		i := d.Index - s.ItemBase
		if d.Index < 0 || (i >= keep && i-keep >= len(tail)) {
			return fmt.Errorf("%w: invalid delta index", ErrResync)
		}
		if i < 0 {
			continue
		}
		var item *view.Item
		if i < keep {
			item = &s.Items[i]
		} else {
			item = &tail[i-keep]
		}
		if item.ID != d.ID || item.DeferredBytes != 0 || item.ToolSummary {
			return fmt.Errorf("%w: delta item mismatch", ErrResync)
		}
	}
	hasPrefixDelta := false
	for _, d := range p.Deltas {
		if i := d.Index - s.ItemBase; i >= 0 && i < keep && (d.Text != "" || d.Thinking != "") {
			hasPrefixDelta = true
			break
		}
	}
	if p.Meta != nil {
		s.Meta = *p.Meta
	}
	cloned := false
	if p.Items != nil {
		if len(tail) == 0 && keep < len(s.Items) {
			// Copy rather than clear: an earlier snapshot copy may still read the
			// shared array, but keeping it would pin the removed payloads.
			s.Items = append(make([]view.Item, 0, keep), s.Items[:keep]...)
			cloned = true
		} else if keep < len(s.Items) || (len(tail) > 0 && hasPrefixDelta) {
			// Do not overwrite the tail (or delta targets in the prefix) of an
			// earlier snapshot copy.
			s.Items = append(s.Items[:keep:keep], tail...)
			cloned = true
		} else if len(tail) > 0 {
			// Pure append cannot affect indices visible to earlier snapshot copies.
			s.Items = append(s.Items, tail...)
		}
		for i := keep; i < len(s.Items); i++ {
			s.Items[i].Freeze()
		}
	}
	if !cloned && hasPrefixDelta {
		s.Items = slices.Clone(s.Items)
	}
	for _, d := range p.Deltas {
		if i := d.Index - s.ItemBase; i >= 0 {
			s.Items[i].Text += d.Text
			s.Items[i].Thinking += d.Thinking
		}
	}
	s.Revision = p.Revision
	return nil
}

// ApplyPatch reports whether the client can continue without resubscribing.
func ApplyPatch(s *Snapshot, p Patch) bool { return s.Apply(p) == nil }
