package daemon

import (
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
	return h.s.nativeFileOwner(h.coldMember), h.s.deleteAllHint(h.logicalID, h.hidden, []catalog.Member{h.coldMember})
}

// A file-backed session can also be removed after confirmed loss.
func (s *Server) nativeFileOwner(m catalog.Member) bool {
	return s.fileDeleteOwner(m) != nil
}

func (s *Server) fileDeleteOwner(m catalog.Member) nativeFileStore {
	if m.Availability != "available" && m.Availability != "missing" || s.backends == nil {
		return nil
	}
	i, ok := s.backends.Lookup(m.Instance)
	d := fileStore(i.Driver)
	if !ok || i.Kind != m.Key.Kind || d == nil || d.DiscoveryNamespace() != m.Key.Namespace || d.RelativeFile(m.Key) == "" {
		return nil
	}
	return d
}

func (s *Server) mutationWriterBlocked(m catalog.Member) bool {
	d := s.fileDeleteOwner(m)
	return d == nil || d.MutationFenced(m.Key) || s.blockedRouteWriter(m.Instance, m.Key)
}

// Never use a caller's file, or an instance alias, to authorize mutation.
// Only the original instance can supply the storage namespace and locator.
func (s *Server) mutateLogicalFile(ctx context.Context, row catalog.Logical, m catalog.Member, rename bool, name string, selected *session.MutationIdentity) error {
	kind := deleteNativeFile
	if rename {
		kind = renameNativeFile
		if selected != nil {
			// Only the public file dispatcher supplies an alias selection.
			if row.Hidden || s.primaryFilePath(m) == "" {
				return logicalUnavailable("unverified_identity")
			}
			kind = renameFile
		}
		var err error
		name, err = nativeSessionName(name)
		if err != nil {
			return err
		}
	} else if d := s.missingFileOwner(ctx, m); d != nil {
		return s.confirmMissingFile(ctx, row, m, d, false)
	}
	// A writer may flush on close, but must not replace or truncate the
	// selected history. Keep the file alias's earlier selection if present.
	d := s.fileDeleteOwner(m)
	if d == nil {
		return logicalUnavailable("native_owner_unavailable")
	}
	if selected == nil {
		rel := d.RelativeFile(m.Key)
		identity, err := session.CaptureMutationIdentity(filepath.Join(d.DiscoveryNamespace(), rel))
		if err != nil {
			return logicalUnavailable("unverified_identity")
		}
		selected = &identity
	}
	check := func(ctx context.Context) error {
		if kind == renameFile {
			file := s.primaryFilePath(m)
			target, err := s.fileMutationTarget(ctx, file, row.ID)
			if err != nil || target.key != m.Key {
				return logicalUnavailable("unverified_identity")
			}
			st, err := os.Lstat(file)
			if err != nil || !selected.Matches(st) {
				return logicalUnavailable("unverified_identity")
			}
			return nil
		}
		if s.mutationWriterBlocked(m) {
			return logicalUnavailable("writer_busy")
		}
		return s.index.CheckNativeMutation(ctx, row.ID, m.Key)
	}
	record := func() error {
		if rename {
			return s.index.RecordScopedNativeName(s.ctx, row.ID, m.Key, name)
		}
		return s.index.RecordNativeDeletion(s.ctx, row.ID, m.Key)
	}
	mutate := func(commit nativeCommit) error {
		if err := check(ctx); err != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		err := s.withFileMutation(ctx, row, m, *selected, commit.selected, func(f session.FileMutation) error {
			if err := check(ctx); err != nil {
				return logicalUnavailable("native_mutation_unavailable")
			}
			if rename {
				if err := f.Rename(name); err != nil {
					return err
				}
			} else if err := f.Delete(); err != nil {
				return err
			}
			return commit.record(record)
		})
		if err == nil {
			s.changed()
		}
		return err
	}
	return s.withLogicalMutation(ctx, row, kind, name, check, mutate)
}

func (s *Server) withFileMutation(ctx context.Context, row catalog.Logical, m catalog.Member, selected session.MutationIdentity, floor os.FileInfo, run func(session.FileMutation) error) error {
	i, on := s.backends.Lookup(m.Instance)
	d := fileStore(i.Driver)
	if !on || d == nil || i.Kind != m.Key.Kind || d.DiscoveryNamespace() != m.Key.Namespace {
		return logicalUnavailable("native_owner_unavailable")
	}
	rel := d.RelativeFile(m.Key)
	if rel == "" {
		return logicalUnavailable("unverified_identity")
	}
	file := filepath.Join(d.DiscoveryNamespace(), rel)
	if err := d.ProbeMetadata(ctx, m.Key); err != nil {
		return logicalUnavailable("unverified_identity")
	}
	st, err := os.Lstat(file)
	if err != nil || !d.MatchesFile(m.Key, st) || !session.SingleLink(st) {
		return logicalUnavailable("unverified_identity")
	}
	if !selected.Matches(st) || floor != nil && (!os.SameFile(st, floor) || st.Size() < floor.Size()) {
		return logicalUnavailable("unverified_identity")
	}
	selected = session.SelectedMutationIdentity(file, st)
	if _, err := d.CreatedLease(m.Key, row.CWD, rel); err != nil {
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
	selected os.FileInfo
	record   func(func() error) error
}

type mutationKind uint8

const (
	deleteNativeFile mutationKind = iota
	renameNativeFile
	renameFile
	deleteAllMembers
	confirmMissingFile
)

func (s *Server) withLogicalMutation(ctx context.Context, row catalog.Logical, kind mutationKind, name string, check func(context.Context) error, mutate func(nativeCommit) error) error {
	id := row.ID
	release, err := s.reserveLogicalOpen(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	// Hide and restore take the same reservation. A public alias cannot
	// authorize a live rename if the row was hidden while we waited.
	if row.Hidden || kind == renameFile {
		current, err := s.index.Get(ctx, id)
		if err != nil {
			return err
		}
		if current.Hidden != row.Hidden {
			return logicalUnavailable("delete_changed")
		}
	}
	s.mu.Lock()
	h := s.byLogical[id]
	s.mu.Unlock()
	if h == nil {
		return mutate(nativeCommit{record: func(record func() error) error { return record() }})
	}
	done := make(chan error, 1)
	if h.post(func() {
		// A missing file never authorizes closing or forcing a writer.
		if kind == confirmMissingFile && h.scopedMutationBusy() {
			done <- logicalUnavailable("writer_busy")
			return
		}
		if kind == renameFile && (h.phase == proto.PhaseStarting || h.phase == proto.PhaseStopping) {
			done <- problem(proto.CodeBusy, "writer busy")
			return
		}
		if h.retired || h.logicalID != id || h.routes.transition.Load() || h.routes.hasWork() || h.busy() || h.routes.hasDebt() || h.routes.writeFenced() || h.routes.nativeMutationPending {
			done <- logicalUnavailable("writer_busy")
			return
		}
		w, epoch := h.routes.writer, h.routes.epoch
		// A public rename retains its writer. All other native edits
		// require the writer to have been released before commit.
		wantWriter := w
		if kind != renameFile {
			wantWriter = nil
		}
		h.routes.nativeMutationPending = true // submit admission fence, independent of the close generation
		h.routes.transition.Store(true)
		finish := func(err error) {
			h.routes.nativeMutationPending = false
			h.routes.transition.Store(false)
			if err == nil {
				if h.routes.epoch != epoch || h.retired || h.routes.writer != wantWriter {
					err = logicalUnavailable("stale_binding")
				} else if kind == renameNativeFile || kind == renameFile {
					h.state.Name = name
					h.refreshSelectedFile()
				} else {
					h.retire("deleted")
				}
			}
			if deletionIncomplete(err) {
				h.retire("history_changed")
			}
			if !h.retired {
				h.publish()
			}
			if err == nil && wantWriter != nil {
				s.changed()
			}
			done <- err
		}
		afterClose := func(err error) {
			if err != nil || h.routes.writer != nil || h.routes.epoch != epoch || h.retired {
				if err != nil && w != nil && w == h.routes.writer && h.routes.epoch == epoch {
					h.routes.cleanupFenced = true
				}
				if err == nil {
					err = logicalUnavailable("stale_binding")
				}
				finish(err)
				return
			}
			// The cold grace timer cannot retire this reader before the file
			// worker hands its transaction back. New submissions remain fenced.
			prior, floor := h.phase, h.selected
			h.phase = proto.PhaseStopping
			h.ops.Go(func() {
				e := mutate(nativeCommit{selected: floor, record: func(record func() error) error {
					err, ok := askActor(context.Background(), h, func() error {
						if h.retired || h.routes.writer != nil || h.routes.epoch != epoch || h.logicalID != id || !h.routes.transition.Load() {
							return logicalUnavailable("stale_binding")
						}
						return record()
					})
					if !ok {
						return logicalUnavailable("session_closed")
					}
					return err
				}})
				h.post(func() { h.phase = prior; finish(e) })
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
				if kind == renameFile {
					h.renameOwnedFile(ctx, probe, name, check, finish)
					return
				}
				h.releaseClosedRoute(afterClose)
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
