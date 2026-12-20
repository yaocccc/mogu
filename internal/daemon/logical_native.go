package daemon

import (
	"context"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// Match the logical delete branch, not the selected route or live writer.
func (h *handle) nativeDeleteHint(file string) (bool, string) {
	if file != "" || h.logicalID == "" || h.creation != nil {
		return false, ""
	}
	return h.s.nativePiOwner(h.coldMember), h.s.deleteAllHint(h.logicalID, h.hidden, []catalog.Member{h.coldMember})
}

// A Pi session can also be removed after confirmed loss.
func (s *Server) nativePiOwner(m catalog.Member) bool {
	return s.piDeleteOwner(m) != nil
}

func (s *Server) piDeleteOwner(m catalog.Member) *pi.Driver {
	if m.Key.Kind != "pi" || m.Availability != "available" && m.Availability != "missing" || s.backends == nil {
		return nil
	}
	i, ok := s.backends.Lookup(m.Instance)
	d, piOwner := i.Driver.(*pi.Driver)
	tag, _, loc := pi.SplitLocator(m.Key)
	if !ok || i.Kind != "pi" || !piOwner || d.DiscoveryNamespace() != m.Key.Namespace || !loc || tag == "" {
		return nil
	}
	return d
}

func (s *Server) mutationWriterBlocked(m catalog.Member) bool {
	d := s.piDeleteOwner(m)
	return d == nil || d.MutationFenced(m.Key) || s.blockedRouteWriter(m.Instance, m.Key)
}

// Never use a caller's file, or an instance alias, to authorize mutation.
// Only the original Pi instance can supply the storage namespace and locator.
func (s *Server) mutateLogicalPi(ctx context.Context, row catalog.Logical, m catalog.Member, rename bool, name string, selected *session.MutationIdentity) error {
	kind := deletePi
	if rename {
		kind = renamePi
		var err error
		name, err = nativeSessionName(name)
		if err != nil {
			return err
		}
	} else if d := s.missingPiDriver(ctx, m); d != nil {
		return s.deleteMissingPi(ctx, row, m, d, false)
	}
	// A writer may flush on close, but must not replace or truncate the
	// selected history. Keep the file alias's earlier selection if present.
	if s.piDeleteOwner(m) == nil {
		return logicalUnavailable("native_owner_unavailable")
	}
	if selected == nil {
		_, rel, _ := pi.SplitLocator(m.Key)
		identity, err := session.CaptureMutationIdentity(filepath.Join(m.Key.Namespace, rel))
		if err != nil {
			return logicalUnavailable("unverified_identity")
		}
		selected = &identity
	}
	check := func(ctx context.Context) error {
		if s.mutationWriterBlocked(m) {
			return logicalUnavailable("writer_busy")
		}
		return s.index.CheckPiMutation(ctx, row.ID, m.Key)
	}
	record := func() error {
		if rename {
			return s.index.RecordScopedPiName(s.ctx, row.ID, m.Key, name)
		}
		return s.index.RecordPiDeletion(s.ctx, row.ID, m.Key)
	}
	mutate := func(commit nativeCommit) error {
		if err := check(ctx); err != nil {
			return logicalUnavailable("native_mutation_unavailable")
		}
		err := s.withPiMutation(ctx, row, m, *selected, commit.selected, func(f *session.MutationFile) error {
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

func (s *Server) withPiMutation(ctx context.Context, row catalog.Logical, m catalog.Member, selected session.MutationIdentity, floor os.FileInfo, run func(*session.MutationFile) error) error {
	i, on := s.backends.Lookup(m.Instance)
	d, ok := i.Driver.(*pi.Driver)
	if !on || !ok || i.Kind != "pi" || d.DiscoveryNamespace() != m.Key.Namespace {
		return logicalUnavailable("native_owner_unavailable")
	}
	tag, rel, ok := pi.SplitLocator(m.Key)
	if !ok || tag == "" {
		return logicalUnavailable("unverified_identity")
	}
	file := filepath.Join(m.Key.Namespace, rel)
	if err := d.ProbeMetadata(ctx, m.Key); err != nil {
		return logicalUnavailable("unverified_identity")
	}
	st, err := os.Lstat(file)
	if err != nil || pi.InodeTag(st) != tag || !pi.SingleLink(st) {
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
	if err != nil || !selected.Matches(current) || !pi.SingleLink(current) {
		return logicalUnavailable("unverified_identity")
	}
	f, err := session.InspectSelectedMutationFile(file, m.Key.ID, selected)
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
	deletePi mutationKind = iota
	renamePi
	deleteAllMembers
	deleteMissingPi
)

func (s *Server) withLogicalMutation(ctx context.Context, row catalog.Logical, kind mutationKind, name string, check func(context.Context) error, mutate func(nativeCommit) error) error {
	id := row.ID
	release, err := s.reserveLogicalOpen(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	// Restore takes the same reservation. Recheck before touching a writer
	// or native history in case another client restored the row while we waited.
	if row.Hidden {
		current, err := s.index.Get(ctx, id)
		if err != nil {
			return err
		}
		if !current.Hidden {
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
		if kind == deleteMissingPi && h.scopedMutationBusy() {
			done <- logicalUnavailable("writer_busy")
			return
		}
		direct := h.client != nil
		if direct && (!row.Hidden || kind != deletePi && kind != renamePi || h.scopedMutationBusy() || h.creation != nil) {
			done <- logicalUnavailable("writer_busy")
			return
		}
		if h.retired || h.logicalID != id || h.routes.transition.Load() || h.routes.hasWork() || h.busy() || h.routes.hasDebt() || h.routes.bindingClosing() || h.routes.nativeMutationPending {
			done <- logicalUnavailable("writer_busy")
			return
		}
		w, epoch := h.routes.writer, h.routes.epoch
		h.routes.nativeMutationPending = true // submit admission fence, independent of the close generation
		h.routes.transition.Store(true)
		finish := func(err error) {
			h.routes.nativeMutationPending = false
			h.routes.transition.Store(false)
			if err == nil {
				if h.routes.epoch != epoch || h.routes.writer != nil || h.retired {
					err = logicalUnavailable("stale_binding")
				} else if kind == renamePi {
					h.state.Name = name
					h.refreshSelectedFile()
				} else {
					if kind == deleteMissingPi {
						h.created = false // retire must not try to unlink an empty draft
					}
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
			if err != nil || h.client != nil || h.routes.writer != nil || h.routes.epoch != epoch || h.retired {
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
		if direct {
			h.stopHiddenWriter(ctx, check, afterClose)
			return
		}
		if w == nil {
			afterClose(nil)
			return
		}
		if !w.CanConfirmIdle() {
			finish(logicalUnavailable("writer_busy"))
			return
		}
		h.routes.closing = w
		h.probeRouteIdle(ctx, check, func(idle bool) {
			if idle && h.routes.closing == w && !h.busy() && !h.routes.inFlight() {
				h.releaseClosedRoute(afterClose)
				return
			}
			if h.routes.closing == w {
				h.routes.closing = nil
			}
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

// The hidden row has no public file alias. Hold the logical mutation fence
// while proving the existing direct writer idle, then use the same native
// transaction as a controller writer. A changed file never authorizes a stop.
func (h *handle) stopHiddenWriter(ctx context.Context, check func(context.Context) error, then func(error)) {
	c, epoch := h.client, h.routes.epoch
	selected := session.SelectedMutationIdentity(h.file, h.selected)
	h.mayClose(false, func(err error) {
		if err != nil {
			then(err)
			return
		}
		if h.retired || h.client != c || h.routes.epoch != epoch || h.routes.hasWork() || h.routes.hasDebt() || h.routes.bindingClosing() {
			then(logicalUnavailable("writer_busy"))
			return
		}
		target, err := h.s.piMutationTarget(ctx, h.file, h.logicalID)
		if err != nil || !h.matchesPiFile(target.key) || check(ctx) != nil {
			then(logicalUnavailable("unverified_identity"))
			return
		}
		selected, err = h.selectedIdentity(selected)
		if err != nil {
			then(err)
			return
		}
		h.stop(func(err error) {
			if err != nil {
				h.routes.cleanupFenced = true
			} else {
				_, err = h.selectedIdentity(selected)
			}
			then(err)
		})
	})
}
