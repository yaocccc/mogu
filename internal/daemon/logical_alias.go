package daemon

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"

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

func (s *Server) legacyInstance() (driver.Instance, piLocator, bool) {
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
		msg = "Session unavailable. Reopen it from the history list with a compatible client."
	}
	return &proto.Error{Code: proto.CodeUnavailable, Reason: reason, Message: msg}
}

// fileMember resolves a candidate from the caller's file by descriptor identity
// and header; never accept a caller-supplied native key, ID or namespace.
func (s *Server) fileMember(ctx context.Context, file string, importNew bool) (catalog.Logical, catalog.Member, error) {
	var v catalog.Logical
	var m catalog.Member
	i, l, ok := s.legacyInstance()
	if !ok {
		return v, m, logicalUnavailable("not_legacy_pi")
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

// legacyPath returns a candidate only for the configured Pi store. The open
// and mutation paths revalidate it under the existing Pi ownership checks.
func (s *Server) legacyPath(m catalog.Member) string {
	i, l, ok := s.legacyInstance()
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
	return len(ms) == 1 && !v.Hidden && s.legacyPath(ms[0]) != ""
}
func (s *Server) legacyVisible(v catalog.Logical, ms []catalog.Member) bool {
	return s.legacyVisibleContext(s.ctx, v, ms)
}

func (s *Server) legacyVisibleContext(ctx context.Context, v catalog.Logical, ms []catalog.Member) bool {
	return s.hasPiAlias(v, ms) && s.index.CompatiblePi(ctx, v.ID, ms[0].Key)
}

func (s *Server) pureMember(ctx context.Context, v catalog.Logical) (catalog.Member, error) {
	ms, err := s.index.Members(ctx, v.ID)
	if err != nil {
		return catalog.Member{}, err
	}
	if !s.legacyVisibleContext(ctx, v, ms) {
		return catalog.Member{}, logicalUnavailable("logical_session_required")
	}
	return ms[0], nil
}

func (s *Server) checkFileAccess(ctx context.Context, file string) error {
	if s.index == nil {
		return nil
	}
	v, _, err := s.fileMember(ctx, file, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.pureMember(ctx, v)
	return err
}

// Membership published by the live writer supersedes the original cold snapshot.
func (h *handle) timelineMembership() []catalog.Member {
	if now := h.routes.membership.Load(); now != nil {
		return *now
	}
	return h.timelineMembers
}

func (h *handle) sameColdMember(ms []catalog.Member) bool {
	if current := h.timelineMembership(); current != nil {
		return slices.Equal(current, ms)
	}
	if len(ms) != 1 {
		return h.coldMember == (catalog.Member{})
	}
	return h.coldMember == ms[0]
}

func readsHistory(method string) bool {
	return method == proto.MethodSessionSubscribe || method == proto.MethodSessionHistory ||
		method == proto.MethodSessionItemChunk || method == proto.MethodFSPreview
}

// Called before legacy operations addressed by a known handle (not just open).
// A logical-only reader must never fall through to ensureLive/legacy fork.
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
	if h.usesController() {
		if !p.logical.Load() {
			return logicalUnavailable("logical_session_required")
		}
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
		case method == proto.MethodSessionDialog:
			if !p.nativeDialogsEnabled() {
				return logicalUnavailable("negotiation_required")
			}
			return nil // actor checks subscription, live occurrence and binding epoch
		case method == proto.MethodSessionClose:
			return nil
		case method == proto.MethodSessionFork:
			if !p.routes.Load() {
				return logicalUnavailable("unsupported_fork")
			}
			return nil // actor checks explicit opt-in, ownership and the selected cursor
		}
		return logicalUnavailable("read_only")
	}
	s.mu.Lock()
	id, creation := h.logicalID, h.creation
	s.mu.Unlock()
	if creation != nil {
		// An unbound reservation isn't an alias or a general-purpose handle.
		if (p != creation.creator && method != proto.MethodSessionSubscribe) || method == proto.MethodSessionOpen || method == proto.MethodSessionFork {
			return logicalUnavailable("identity_pending")
		}
		return nil
	}
	if id != "" {
		v, err := s.index.Get(ctx, id)
		if err != nil {
			return err
		}

		if reading && p.logical.Load() {
			v.Hidden = false
		}
		// Taking back a native queue is safe on a negotiated Pi alias even
		// while its accepted submissions fence out legacy commands. Fork only
		// reads the source and writes a new file; it never takes the writer.
		aliasOnly := method == proto.MethodSessionDialog || p.routes.Load() &&
			(reading || method == proto.MethodSessionWorkerTranscript || method == proto.MethodSessionDequeue || method == proto.MethodSessionFork)
		ms, e := s.index.Members(ctx, id)
		if e != nil {
			return e
		}
		if !s.hasPiAlias(v, ms) || !aliasOnly && !s.index.CompatiblePi(ctx, v.ID, ms[0].Key) {
			return logicalUnavailable("logical_session_required")
		}
		return nil
	}
	// An unnegotiated Pi draft can predate its first saved native record.
	// Do not let that handle bypass ownership if discovery has since claimed it.
	if s.index != nil && h.file != "" {
		st, err := os.Lstat(h.file)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Size() > 0 {
			return s.checkFileAccess(ctx, h.file)
		}
	}
	return nil
}
