package daemon

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

type piLocator interface {
	DiscoveryNamespace() string
	ProbeMetadata(context.Context, driver.NativeKey) error
}

func (s *Server) primaryPiInstance() (driver.Instance, piLocator, bool) {
	for _, i := range s.backends.Instances() {
		l, ok := i.Driver.(piLocator)
		if i.Kind == "pi" && ok && l.DiscoveryNamespace() == filepath.Join(s.cfg.AgentDir, "sessions") {
			return i, l, true
		}
	}
	return driver.Instance{}, nil, false
}

func logicalUnavailable(reason string) error {
	msg := "session unavailable: " + reason
	if reason == "logical_session_required" {
		msg = "Session unavailable. Reopen it from the history list."
	}
	return &proto.Error{Code: proto.CodeUnavailable, Reason: reason, Message: msg}
}

// fileMember resolves a candidate from the caller's file by descriptor identity
// and header; never accept a caller-supplied native key, ID or namespace.
func (s *Server) fileMember(ctx context.Context, file string, importNew bool) (catalog.Logical, catalog.Member, error) {
	var v catalog.Logical
	var m catalog.Member
	i, l, ok := s.primaryPiInstance()
	if !ok {
		return v, m, logicalUnavailable("not_primary_pi")
	}
	path, err := s.sessionPath(file, false)
	if err != nil {
		return v, m, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return v, m, err
	}
	tag := pi.InodeTag(st)
	if tag == "" || !pi.SingleLink(st) {
		return v, m, logicalUnavailable("unverified_identity")
	}
	root := l.DiscoveryNamespace()
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return v, m, logicalUnavailable("unverified_identity")
	}
	hdr, err := session.ReadHeader(path, "")
	if err != nil {
		if pending, e := s.index.ReservedPathPending(ctx, root, rel); e != nil {
			return v, m, e
		} else if pending {
			return v, m, logicalUnavailable("identity_pending")
		}
		return v, m, err
	}
	m = catalog.Member{Instance: i.ID, Availability: "available", Key: driver.NativeKey{Kind: "pi", Namespace: root, ID: hdr.ID, Discriminator: tag + ":" + rel}}
	if err = l.ProbeMetadata(ctx, m.Key); err != nil {
		return v, m, err
	}
	v, err = s.index.Resolve(ctx, m.Key)
	if errors.Is(err, sql.ErrNoRows) {
		meta := driver.Metadata{Key: m.Key, CWD: hdr.Cwd}
		if importNew {
			v, _, err = s.index.Observe(ctx, i.ID, meta)
			if err == nil && v.ID == "" {
				err = logicalUnavailable("identity_pending")
			}
		} else if pending, e := s.index.CreatePending(ctx, meta); e != nil {
			err = e
		} else if pending {
			err = logicalUnavailable("identity_pending")
		}
	}
	if err == nil && hdr.Cwd != v.RawCWD && (v.CWD == "" || !filepath.IsAbs(hdr.Cwd) || filepath.Clean(hdr.Cwd) != v.CWD) {
		// A header ID alone does not authorize moving an indexed task into
		// another project, even on the same inode.
		return v, m, logicalUnavailable("cwd_changed")
	}
	return v, m, err
}

// Verify the complete native key on every use of a previously resolved alias.
// This deliberately repeats fileMember after asynchronous reads or updates.
func (s *Server) verifyFileMember(ctx context.Context, file, id string, key driver.NativeKey) (catalog.Logical, catalog.Member, error) {
	row, m, err := s.fileMember(ctx, file, false)
	if err == nil && (row.ID != id || m.Key != key) {
		err = logicalUnavailable("unverified_identity")
	}
	return row, m, err
}

// Match an actor only to the native file it opened. Membership and
// namespace checks are independent of the handle's cached selection.
func (h *handle) matchesPiFile(key driver.NativeKey) bool {
	tag, _, _ := pi.SplitLocator(key)
	return h.state.ID == key.ID && h.selected != nil && pi.InodeTag(h.selected) == tag
}

// primaryPiPath returns a candidate only for the configured Pi store. The open
// and mutation paths revalidate it under the existing Pi ownership checks.
func (s *Server) primaryPiPath(m catalog.Member) string {
	i, l, ok := s.primaryPiInstance()
	if !ok || i.ID != m.Instance || m.Key.Kind != "pi" || m.Key.Namespace != l.DiscoveryNamespace() {
		return ""
	}
	_, rel, ok := pi.SplitLocator(m.Key)
	if !ok {
		return ""
	}
	return filepath.Join(m.Key.Namespace, rel)
}
func (s *Server) hasPiAlias(v catalog.Logical, ms []catalog.Member) bool {
	return len(ms) == 1 && !v.Hidden && s.primaryPiPath(ms[0]) != ""
}
func (h *handle) sameColdMember(ms []catalog.Member) bool {
	return len(ms) == 1 && h.coldMember == ms[0]
}

func readsHistory(method string) bool {
	return method == proto.MethodSessionSubscribe || method == proto.MethodSessionHistory ||
		method == proto.MethodSessionItemChunk || method == proto.MethodFSPreview
}

// A logical-only reader must never fall through to ensureLive or a Pi fork.
func (s *Server) handleAccess(p *peer, h *handle, method string) error {
	return s.handleAccessContext(p.ctx, p, h, method)
}

func (s *Server) handleAccessContext(ctx context.Context, p *peer, h *handle, method string) error {
	// Dropping one's own subscription discloses no history and grants no
	// writer. In particular a previous reader must be able to release a view
	// after its membership changed.
	if method == proto.MethodSessionUnsubscribe {
		return nil
	}
	reading := readsHistory(method)
	s.mu.Lock()
	id, creation := h.logicalID, h.creation
	s.mu.Unlock()
	if creation != nil {
		// An unbound reservation isn't an alias or a general-purpose handle.
		if (p != creation.creator && method != proto.MethodSessionSubscribe) || method == proto.MethodSessionOpen || method == proto.MethodSessionFork {
			return logicalUnavailable("identity_pending")
		}
		if !h.usesController() || reading {
			return nil
		}
	}
	if h.usesController() {
		switch {
		case reading:
			if h.availability != "available" {
				return logicalUnavailable(h.availability)
			}
			ms, err := s.index.Members(ctx, h.logicalID)
			if err != nil {
				return err
			}
			if !h.sameColdMember(ms) {
				return logicalUnavailable("binding_changed")
			}
			return nil
		case method == proto.MethodSessionDialog || method == proto.MethodSessionWorkerTranscript:
			return nil // actor checks subscription, live occurrence and binding epoch
		case method == proto.MethodSessionClose:
			return nil
		case method == proto.MethodSessionFork:
			return nil // actor checks ownership and the selected cursor
		}
		return logicalUnavailable("read_only")
	}
	if id != "" {
		v, err := s.index.Get(ctx, id)
		if err != nil {
			return err
		}

		if reading {
			v.Hidden = false
		}
		// Reads, native dequeue and fork do not acquire the direct Pi writer.
		aliasOnly := method == proto.MethodSessionDialog || reading || method == proto.MethodSessionWorkerTranscript || method == proto.MethodSessionDequeue || method == proto.MethodSessionFork
		ms, e := s.index.Members(ctx, id)
		if e != nil {
			return e
		}
		// Hiding keeps the existing writer's approvals, not a general Pi alias.
		// Until the actor sees the hide it cannot apply the extra live
		// identity check. Never let the catalog alone bypass that check.
		if method == proto.MethodSessionDialog && v.Hidden && h.hidden && h.client != nil && len(ms) == 1 &&
			ms[0].Availability == "available" && h.file != "" && s.primaryPiPath(ms[0]) == h.file && h.matchesPiFile(ms[0].Key) {
			if _, _, err := s.verifyFileMember(ctx, h.file, id, ms[0].Key); err != nil {
				return err
			}
			if _, err := h.selectedIdentity(session.SelectedMutationIdentity(h.file, h.selected)); err != nil {
				return logicalUnavailable("unverified_identity")
			}
			return nil
		}
		if !s.hasPiAlias(v, ms) || !aliasOnly && !s.index.SelectionApplied(ctx, v.ID, ms[0].Key) {
			return logicalUnavailable("logical_session_required")
		}
		return nil
	}
	return logicalUnavailable("unverified_identity")
}
