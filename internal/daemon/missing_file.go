package daemon

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

func (s *Server) resolveMissingFileSession(ctx context.Context, v proto.SessionsDeleteParams) (catalog.Session, error) {
	file, id := v.File, v.LogicalID
	if id == "" {
		i, d, ok := s.primaryFileInstance()
		if !ok {
			return catalog.Session{}, logicalUnavailable("not_primary_store")
		}
		ns := d.Namespace()
		rel, err := filepath.Rel(ns, file)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return catalog.Session{}, logicalUnavailable("unverified_identity")
		}
		id, err = s.index.MissingFileOwner(ctx, i.ID, i.Kind, ns, rel)
		if err != nil {
			return catalog.Session{}, logicalUnavailable("unverified_identity")
		}
	}
	sess, err := s.index.GetSession(ctx, id)
	if err != nil || sess.Hidden {
		return catalog.Session{}, logicalUnavailable("delete_changed")
	}
	if !sess.Native.Present() || s.primaryFilePath(sess.Native) != file {
		return catalog.Session{}, logicalUnavailable("unverified_identity")
	}
	return sess, nil
}

// A delete may resolve a vanished alias. Never pass this
// result to a file mutation, even if a file reappears during confirmation.
func (s *Server) deleteMissingFile(ctx context.Context, v proto.SessionsDeleteParams) (any, error) {
	sess, err := s.resolveMissingFileSession(ctx, v)
	if err != nil {
		return nil, err
	}
	return s.deleteSession(ctx, v, sess, nil, true)
}

func (s *Server) previewMissingFile(ctx context.Context, v proto.SessionsDeleteParams) (proto.SessionsDeletePreviewResult, error) {
	sess, err := s.resolveMissingFileSession(ctx, v)
	if err != nil {
		return proto.SessionsDeletePreviewResult{}, err
	}
	return s.previewDeleteSession(ctx, v, sess, true)
}

func (s *Server) missingFileOwner(ctx context.Context, m catalog.NativeRef) nativeFileStore {
	d := s.fileDeleteOwner(m)
	if d == nil || !errors.Is(d.ProbeMetadata(ctx, m.Key), driver.ErrNotFound) {
		return nil
	}
	return d
}

func (s *Server) planMissingDeletion(ctx context.Context, p *sessionDeletion, d nativeFileStore, byFile bool) {
	row, m := p.Logical, p.Native
	p.missing = true
	p.run = func(commit nativeCommit, preflight bool) error {
		// The logical reservation is already held. Exclude a separate
		// file handle (including an unbound draft) through commit.
		s.disk.Lock()
		defer s.disk.Unlock()
		rel := d.RelativeFile(m.Key)
		if s.hasConflictingFileHandle(filepath.Join(d.Namespace(), rel), row.ID) {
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
		err = commit.record(func() error {
			record := s.index.RecordMissingDeletion
			if preflight {
				record = s.index.CheckMissingDeletion
			}
			if err := record(ctx, row, m, root, byFile); err != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			return nil
		})
		if err == nil && !preflight {
			s.changed()
		}
		return err
	}
}
