package daemon

import (
	"cmp"
	"context"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Match the logical delete branch, not the selected route or live writer.
func (h *handle) nativeDeleteHint(file string) (bool, string) {
	if file != "" || h.logicalID == "" || h.creation != nil {
		return false, ""
	}
	return h.s.fileDeleteOwner(h.nativeRef) != nil, h.s.deleteAllHint(h.logicalID, h.hidden, h.nativeRef)
}

func (s *Server) fileDeleteOwner(m catalog.NativeRef) nativeFileStore {
	if m.Availability != "available" && m.Availability != "missing" || s.backends == nil {
		return nil
	}
	i, ok := s.backends.Lookup(m.Instance)
	d := fileStore(i.Driver)
	if !ok || d == nil || !driverMatchesKey(i, m.Key) || d.RelativeFile(m.Key) == "" {
		return nil
	}
	return d
}

func (s *Server) mutationWriterBlocked(m catalog.NativeRef) bool {
	d := s.fileDeleteOwner(m)
	return d == nil || d.MutationFenced(m.Key) || s.blockedRouteWriter(m.Instance, m.Key)
}

// Never use a caller's file, or an instance alias, to authorize mutation.
// Only the original instance can supply the storage namespace and locator.
func (s *Server) deleteLogicalFile(ctx context.Context, row catalog.Logical, m catalog.NativeRef, selected *session.MutationIdentity) (bool, error) {
	if d := s.missingFileOwner(ctx, m); d != nil {
		return false, s.confirmMissingFile(ctx, row, m, d, false)
	}
	// A writer may flush on close, but must not replace or truncate the
	// selected history. Keep the file alias's earlier selection if present.
	d := s.fileDeleteOwner(m)
	if d == nil {
		return false, logicalUnavailable("native_owner_unavailable")
	}
	if selected == nil {
		rel := d.RelativeFile(m.Key)
		identity, err := session.CaptureMutationIdentity(filepath.Join(d.Namespace(), rel))
		if err != nil {
			return false, logicalUnavailable("unverified_identity")
		}
		selected = &identity
	}
	check := func(ctx context.Context) error {
		if s.mutationWriterBlocked(m) {
			return logicalUnavailable("writer_busy")
		}
		return s.index.CheckNativeMutation(ctx, row.ID, m.Key)
	}
	record := func() error { return s.index.RecordNativeDeletion(s.ctx, row.ID, m.Key) }
	mutate := func(commit nativeCommit) error {
		if commit.selected == nil {
			s.disk.Lock()
			defer s.disk.Unlock()
		}
		if err := check(ctx); err != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		err := s.withFileMutation(ctx, row, m, *selected, commit.selected, func(f session.FileMutation) error {
			if err := check(ctx); err != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			if err := f.Delete(); err != nil {
				return err
			}
			return commit.record(record)
		})
		if err == nil {
			s.changed()
		}
		return err
	}
	err := s.withLogicalMutation(ctx, row, false, check, mutate)
	return err == nil, err
}

func (s *Server) withFileMutation(ctx context.Context, row catalog.Logical, m catalog.NativeRef, selected session.MutationIdentity, floor os.FileInfo, run func(session.FileMutation) error) error {
	d := s.fileDeleteOwner(m)
	if d == nil {
		return logicalUnavailable("native_owner_unavailable")
	}
	rel := d.RelativeFile(m.Key)
	file := filepath.Join(d.Namespace(), rel)
	if err := d.ProbeMetadata(ctx, m.Key); err != nil {
		return logicalUnavailable("unverified_identity")
	}
	st, err := os.Lstat(file)
	if err != nil || !d.MatchesFile(m.Key, st) || !session.SingleLink(st) {
		return logicalUnavailable("unverified_identity")
	}
	if !selected.Matches(st) || floor != nil && !sameOrGrownFile(floor, st) {
		return logicalUnavailable("unverified_identity")
	}
	selected = session.SelectedMutationIdentity(file, st)
	if _, err := d.CreatedLease(m.Key, cmp.Or(row.CWD, row.RawCWD), rel); err != nil {
		return logicalUnavailable("unverified_identity")
	}
	current, err := os.Lstat(file)
	if err != nil || !selected.Matches(current) || !session.SingleLink(current) {
		return logicalUnavailable("unverified_identity")
	}
	f, err := d.InspectFileMutation(m.Key, selected)
	if err != nil {
		return err
	}
	return run(f)
}

// Commit only while the original actor still holds the admission fence.
type nativeCommit struct {
	selected   os.FileInfo
	fromHandle bool
	record     func(func() error) error
}

func (s *Server) withLogicalMutation(ctx context.Context, row catalog.Logical, confirmMissing bool, check func(context.Context) error, mutate func(nativeCommit) error) error {
	id := row.ID
	release, err := s.reserveLogicalOpen(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	// Hide and restore take the same reservation.
	if row.Hidden {
		current, err := s.index.Get(ctx, id)
		if err != nil {
			return err
		}
		if current.Hidden != row.Hidden {
			return logicalUnavailable("delete_changed")
		}
	}
	// Process cleanup can still fail after the catalog has confirmed deletion.
	commitDeletion := func(record func() error) error {
		if err := record(); err != nil {
			return err
		}
		s.clearInbox(id)
		return nil
	}
	h := s.recoveryHandle(id)
	if h == nil {
		err := mutate(nativeCommit{record: commitDeletion})
		if err == nil {
			s.forgetSessionTrust(id)
		}
		return err
	}
	done := make(chan error, 1)
	if h.post(func() {
		// A missing file never authorizes closing or forcing a writer.
		if confirmMissing && h.scopedMutationBusy() {
			done <- logicalUnavailable("writer_busy")
			return
		}
		if h.logicalID != id || h.creation != nil || h.mutationBlocked() {
			done <- logicalUnavailable("writer_busy")
			return
		}
		w, epoch := h.routes.writer, h.routes.epoch
		h.routes.nativeMutation.Store(true) // submit admission fence, independent of the close generation
		finish := func(err error) {
			h.routes.nativeMutation.Store(false)
			if err == nil {
				if h.retired || !h.routes.matchesWriter(nil, epoch) {
					err = logicalUnavailable("stale_binding")
				} else {
					s.forgetSessionTrust(id)
					h.retire("deleted")
				}
			}
			if deletionIncomplete(err) {
				h.retire("history_changed")
			}
			if !h.retired {
				h.publish()
			}
			done <- err
		}
		afterClose := func(err error) {
			if err != nil || !h.routes.matchesWriter(nil, epoch) || h.retired {
				if err != nil {
					h.routes.fenceCleanup(w, epoch)
				}
				if err == nil {
					err = logicalUnavailable("stale_binding")
				}
				finish(err)
				return
			}
			// coldCandidate() checks !mutating(), so this cold handle stays alive
			// until the transaction returns without faking a running writer phase.
			floor := h.selected
			h.ops.Go(func() {
				e := mutate(nativeCommit{selected: floor, fromHandle: true, record: func(record func() error) error {
					err, ok := askActor(context.Background(), h, func() error {
						if h.retired || !h.routes.matchesWriter(nil, epoch) || h.logicalID != id || !h.routes.mutating() {
							return logicalUnavailable("stale_binding")
						}
						return commitDeletion(record)
					})
					if !ok {
						return logicalUnavailable("session_closed")
					}
					return err
				}})
				h.post(func() { finish(e) })
			})
		}
		if w == nil {
			afterClose(nil)
			return
		}
		if !w.CanConfirmIdle() {
			finish(logicalUnavailable("writer_busy"))
			return
		}
		probe, ok := h.routes.beginCloseProbe()
		if !ok {
			finish(logicalUnavailable("writer_busy"))
			return
		}
		h.probeRouteIdle(ctx, check, func(idle bool) {
			if idle && !h.busy() && !h.routes.inFlight() {
				h.releaseRouteWriter(releaseGraceful, afterClose)
				return
			}
			h.routes.finishClose(probe)
			finish(problem(proto.CodeBusy, "writer busy"))
		})
	}) {
		select {
		case err := <-done:
			return err
		case <-h.done:
			select {
			case err := <-done:
				return err
			default:
			}
		}
	}
	return logicalUnavailable("session_closed")
}
