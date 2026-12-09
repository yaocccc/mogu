package proto

import (
	"errors"
	"fmt"
)

// ErrResync means a patch cannot be applied to this snapshot (revision gap or
// mismatched item). The snapshot is left unchanged; the client resubscribes.
var ErrResync = errors.New("patch does not apply; resubscribe")

// Apply advances the snapshot by one patch. It is the reference
// implementation of the patch semantics for every client. Replaced items are
// frozen for layout caching. On error the snapshot is unchanged.
func (s *Snapshot) Apply(p Patch) error {
	if p.Revision != s.Revision+1 {
		return fmt.Errorf("%w: revision %d after %d", ErrResync, p.Revision, s.Revision)
	}
	size := len(s.Items)
	if p.Items != nil {
		if p.Items.Start < 0 || p.Items.Start > size {
			return fmt.Errorf("%w: items start %d of %d", ErrResync, p.Items.Start, size)
		}
		size = p.Items.Start + len(p.Items.Items)
	}
	for _, d := range p.Deltas {
		if d.Index < 0 || d.Index >= size {
			return fmt.Errorf("%w: delta index %d of %d", ErrResync, d.Index, size)
		}
		id := ""
		if p.Items != nil && d.Index >= p.Items.Start {
			id = p.Items.Items[d.Index-p.Items.Start].ID
		} else {
			id = s.Items[d.Index].ID
		}
		if id != d.ID {
			return fmt.Errorf("%w: delta for item %q found %q", ErrResync, d.ID, id)
		}
	}
	if p.Meta != nil {
		s.Meta = *p.Meta
	}
	if p.Items != nil {
		// Never write into the shared backing array of a previous snapshot copy.
		items := append(s.Items[:p.Items.Start:p.Items.Start], p.Items.Items...)
		for i := p.Items.Start; i < len(items); i++ {
			items[i].Freeze()
		}
		s.Items = items
	}
	for _, d := range p.Deltas {
		s.Items[d.Index].Text += d.Text
		s.Items[d.Index].Thinking += d.Thinking
	}
	s.Revision = p.Revision
	return nil
}
