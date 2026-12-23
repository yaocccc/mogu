package daemon

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// A delete may resolve a vanished alias. Never pass this
// result to a file mutation, even if a file reappears during confirmation.
func (s *Server) deleteMissingFile(ctx context.Context, file, id string) error {
	byFile := id == ""
	if byFile {
		i, d, ok := s.primaryFileInstance()
		if !ok {
			return logicalUnavailable("not_primary_store")
		}
		ns := d.DiscoveryNamespace()
		rel, err := filepath.Rel(ns, file)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return logicalUnavailable("unverified_identity")
		}
		id, err = s.index.MissingFileOwner(ctx, i.ID, i.Kind, ns, rel)
		if err != nil {
			return logicalUnavailable("unverified_identity")
		}
	}
	sess, err := s.index.GetSession(ctx, id)
	if err != nil || sess.Hidden {
		return logicalUnavailable("delete_changed")
	}
	if !sess.Native.Present() || s.primaryFilePath(sess.Native) != file {
		return logicalUnavailable("unverified_identity")
	}
	d := s.missingFileOwner(ctx, sess.Native)
	if d == nil {
		return logicalUnavailable("unverified_identity")
	}
	return s.confirmMissingFile(ctx, sess.Logical, sess.Native, d, byFile)
}

func (s *Server) missingFileOwner(ctx context.Context, m catalog.NativeRef) nativeFileStore {
	d := s.fileDeleteOwner(m)
	if d == nil || !errors.Is(d.ProbeMetadata(ctx, m.Key), driver.ErrNotFound) {
		return nil
	}
	return d
}

func (s *Server) confirmMissingFile(ctx context.Context, row catalog.Logical, m catalog.NativeRef, d nativeFileStore, byFile bool) error {
	mutate := func(commit nativeCommit) error {
		// The logical reservation is already held. Exclude a separate
		// file handle (including an unbound draft) through commit.
		s.disk.Lock()
		defer s.disk.Unlock()
		rel := d.RelativeFile(m.Key)
		s.mu.Lock()
		alias := s.files[filepath.Join(d.DiscoveryNamespace(), rel)]
		conflict := alias != nil && alias != s.byLogical[row.ID]
		s.mu.Unlock()
		if conflict {
			return logicalUnavailable("writer_busy")
		}
		if s.mutationWriterBlocked(m) {
			return logicalUnavailable("cleanup_pending")
		}
		// Probe again under the admission fence, bracketing the probe with
		// the root identity that discovery pinned for this exact instance.
		root, err := d.DiscoveryFingerprint(ctx)
		if err != nil || root == "" || !errors.Is(d.ProbeMetadata(ctx, m.Key), driver.ErrNotFound) {
			return logicalUnavailable("unverified_identity")
		}
		if after, err := d.DiscoveryFingerprint(ctx); err != nil || after != root {
			return logicalUnavailable("unverified_identity")
		}
		return commit.record(func() error {
			if err := s.index.RecordMissingDeletion(ctx, row, m, root, byFile); err != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			return nil
		})
	}
	err := s.withLogicalMutation(ctx, row, true, nil, mutate)
	if err == nil {
		s.changed()
	}
	return err
}
