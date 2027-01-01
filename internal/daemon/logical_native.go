package daemon

import (
	"cmp"
	"context"
	"errors"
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
func (s *Server) planFileDeletion(ctx context.Context, p *sessionDeletion, selected *session.MutationIdentity) error {
	row, m := p.Logical, p.Native
	// A writer may flush on close, but must not replace or truncate the
	// selected history. Keep the file alias's earlier selection if present.
	d := s.fileDeleteOwner(m)
	if d == nil {
		return logicalUnavailable("native_owner_unavailable")
	}
	rel := d.RelativeFile(m.Key)
	file := filepath.Join(d.Namespace(), rel)
	if selected == nil {
		identity, err := session.CaptureMutationIdentity(file)
		if err != nil {
			return logicalUnavailable("unverified_identity")
		}
		selected = &identity
	}
	p.check = func(ctx context.Context) error {
		if s.mutationWriterBlocked(m) || s.hasConflictingFileHandle(file, row.ID) {
			return logicalUnavailable("writer_busy")
		}
		if pending, err := s.index.ReservedPathPending(ctx, m.Key.Kind, m.Key.Namespace, rel); err != nil || pending {
			return logicalUnavailable("native_mutation_unavailable")
		}
		return s.index.CheckNativeMutation(ctx, row.ID, m.Key)
	}
	record := func() error { return s.index.RecordNativeDeletion(s.ctx, row.ID, m.Key) }
	p.run = func(commit nativeCommit, preflight bool) error {
		// Direct deletion skips cold open. With the logical ID reserved, read
		// idle evidence before taking the global disk lock, never during group
		// commit. The normal mutation checks below still have to pass.
		if !commit.fromHandle && (!p.group || preflight) && errors.Is(p.check(ctx), catalog.ErrUnresolved) {
			if st, err := os.Lstat(file); err == nil && selected.Matches(st) {
				s.reconcileOpen(ctx, row.ID, file, st)
			}
		}
		if commit.selected == nil {
			s.disk.Lock()
			defer s.disk.Unlock()
		}
		if err := p.check(ctx); err != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		err := s.withFileMutation(ctx, row, m, *selected, commit.selected, func(f session.FileMutation) error {
			if err := p.check(ctx); err != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			if preflight {
				return nil
			}
			if err := f.Delete(); err != nil {
				return err
			}
			p.physical = true
			if err := commit.record(record); err != nil {
				return logicalUnavailable("delete_unknown")
			}
			return nil
		})
		if p.physical {
			s.changed()
		}
		return err
	}
	return nil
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
	finish     func(error) error
}

// As for group admission, the caller reserves the logical ID before checking
// membership and keeps it reserved until mutation completes.
func (s *Server) withLogicalMutation(ctx context.Context, row catalog.Logical, confirmMissing bool, check func(context.Context) error, mutate func(nativeCommit) error) error {
	commit, err := s.prepareLogicalMutation(ctx, row.ID, confirmMissing, check)
	if err != nil {
		return err
	}
	return commit.finish(mutate(commit))
}

// The caller holds the logical reservation. Leave admission fenced after
// idle proof and graceful close until the caller invokes finish exactly once.
func (s *Server) prepareLogicalMutation(ctx context.Context, id string, confirmMissing bool, check func(context.Context) error) (nativeCommit, error) {
	h := s.recoveryHandle(id)
	if h == nil {
		return nativeCommit{
			record: func(record func() error) error { return record() },
			finish: func(err error) error {
				if err == nil {
					s.forgetSessionTrust(id)
				}
				return err
			},
		}, nil
	}
	type admission struct {
		commit nativeCommit
		err    error
	}
	done := make(chan admission, 1)
	if h.post(func() {
		// A missing file never authorizes closing or forcing a writer.
		if confirmMissing && h.scopedMutationBusy() {
			done <- admission{err: logicalUnavailable("writer_busy")}
			return
		}
		if h.logicalID != id || h.creation != nil || h.mutationBlocked() {
			done <- admission{err: logicalUnavailable("writer_busy")}
			return
		}
		w, epoch := h.routes.writer, h.routes.epoch
		h.routes.nativeMutation.Store(true) // submit admission fence, independent of the close generation
		finish := func(err error) error {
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
			return err
		}
		fail := func(err error) { done <- admission{err: finish(err)} }
		afterClose := func(err error) {
			if err != nil || !h.routes.matchesWriter(nil, epoch) || h.retired {
				if err != nil {
					h.routes.fenceCleanup(w, epoch)
				}
				if err == nil {
					err = logicalUnavailable("stale_binding")
				}
				fail(err)
				return
			}
			// Cold eviction observes the mutation fence. Keep the actor's
			// shutdown wait active through the off-actor native work.
			h.ops.Add(1)
			done <- admission{commit: nativeCommit{
				selected: h.selected, fromHandle: true,
				record: func(record func() error) error {
					err, ok := askActor(context.Background(), h, func() error {
						if h.retired || !h.routes.matchesWriter(nil, epoch) || h.logicalID != id || !h.routes.mutating() {
							return logicalUnavailable("stale_binding")
						}
						return record()
					})
					if !ok {
						return logicalUnavailable("session_closed")
					}
					return err
				},
				finish: func(err error) error {
					defer h.ops.Done()
					result, ok := askActor(context.Background(), h, func() error { return finish(err) })
					if !ok {
						if err != nil {
							return err
						}
						return logicalUnavailable("delete_partial")
					}
					return result
				},
			}}
		}
		if w == nil {
			afterClose(nil)
			return
		}
		if !w.CanConfirmIdle() {
			fail(logicalUnavailable("writer_busy"))
			return
		}
		probe, ok := h.routes.beginCloseProbe()
		if !ok {
			fail(logicalUnavailable("writer_busy"))
			return
		}
		h.probeRouteIdle(ctx, check, func(idle bool) {
			if idle && !h.busy() && !h.routes.inFlight() {
				h.releaseRouteWriter(releaseGraceful, afterClose)
				return
			}
			h.routes.finishClose(probe)
			fail(problem(proto.CodeBusy, "writer busy"))
		})
	}) {
		select {
		case a := <-done:
			return a.commit, a.err
		case <-h.done:
			select {
			case a := <-done:
				return a.commit, a.err
			default:
			}
		}
	}
	return nativeCommit{}, logicalUnavailable("session_closed")
}
