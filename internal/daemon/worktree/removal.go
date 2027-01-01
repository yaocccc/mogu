package worktree

import (
	"context"
	"os"
	"path/filepath"
)

// Removal records the filesystem evidence used to verify consent. It is
// not a lease: the caller checks again under its deletion fence.
type Removal struct {
	Root, Common, Owner string
	Checkout, Marker    os.FileInfo
}

// InspectRemoval validates the checkout and, when supplied, the distinct
// owning checkout. The gitfile must predate the session (Unix milliseconds).
func (r Runner) InspectRemoval(ctx context.Context, project, cwd string, created int64, ownerCWD *string) (Removal, bool) {
	p, err := r.resolve(ctx, project)
	if err != nil || r.checkMember(ctx, p, cwd, true) != nil {
		return Removal{}, false
	}
	// A forced removal must not take another registered checkout with it.
	for _, other := range p.registered {
		if rel, err := filepath.Rel(cwd, other); err != nil || rel != "." && filepath.IsLocal(rel) {
			return Removal{}, false
		}
	}
	// A replacement at the old path can pass Git's membership checks.
	// The checkout's gitfile must predate the session.
	checkout, err := os.Lstat(cwd)
	if err != nil || !checkout.IsDir() || !r.OwnedByUser(checkout) {
		return Removal{}, false
	}
	marker, err := os.Lstat(filepath.Join(cwd, ".git"))
	if err != nil || !marker.Mode().IsRegular() || !r.OwnedByUser(marker) || marker.ModTime().UnixMilli() >= created {
		return Removal{}, false
	}
	check := Removal{Root: p.entries[0].Cwd, Common: p.common, Checkout: checkout, Marker: marker}
	if ownerCWD != nil {
		owner, err := filepath.EvalSymlinks(*ownerCWD)
		if err != nil || owner == cwd {
			return Removal{}, false
		}
		if owner != check.Root && r.checkMember(ctx, p, owner, false) != nil {
			return Removal{}, false
		}
		check.Owner = owner
	}
	return check, true
}
