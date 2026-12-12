package daemon

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
	return &proto.Error{Code: proto.CodeUnavailable, Reason: reason, Message: "logical session unavailable: " + reason}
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
	tag := legacyInode(st)
	if tag == "" || !singleNativeLink(st) {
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

// legacyPath returns a candidate only for the configured Pi store. The open
// and mutation paths revalidate it under the existing Pi ownership checks.
func (s *Server) legacyPath(m catalog.Member) string {
	i, l, ok := s.legacyInstance()
	if !ok || i.ID != m.Instance || m.Key.Kind != "pi" || m.Key.Namespace != l.DiscoveryNamespace() {
		return ""
	}
	_, rel, ok := strings.Cut(m.Key.Discriminator, ":")
	if !ok || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || filepath.Ext(rel) != ".jsonl" {
		return ""
	}
	return filepath.Join(m.Key.Namespace, rel)
}
func (s *Server) legacyVisible(v catalog.Logical, ms []catalog.Member) bool {
	return len(ms) == 1 && !v.Hidden && s.legacyPath(ms[0]) != "" && s.index.CompatiblePi(s.ctx, v.ID, ms[0].Key)
}

func (s *Server) pureMember(ctx context.Context, v catalog.Logical) (catalog.Member, error) {
	ms, err := s.index.Members(ctx, v.ID)
	if err != nil {
		return catalog.Member{}, err
	}
	if !s.legacyVisible(v, ms) {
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

func (h *handle) sameColdMember(ms []catalog.Member) bool {
	if now := h.routes.membership.Load(); now != nil {
		return slices.Equal(*now, ms)
	}
	if h.timelineMembers != nil {
		return slices.Equal(h.timelineMembers, ms)
	}
	if len(ms) != 1 {
		return h.coldMember == (catalog.Member{})
	}
	return h.coldMember == ms[0]
}

// Called before legacy operations addressed by a known handle (not just open).
// A logical-only reader must never fall through to ensureLive/legacy fork.
func (s *Server) handleAccess(p *peer, h *handle, method string) error {
	// Dropping one's own subscription discloses no history and grants no
	// writer. In particular a previous reader must be able to release a view
	// after its membership changed.
	if method == proto.MethodSessionUnsubscribe {
		return nil
	}
	if h.usesController() {
		if !p.logical.Load() {
			return logicalUnavailable("logical_session_required")
		}
		switch method {
		case proto.MethodSessionSubscribe, proto.MethodSessionHistory, proto.MethodSessionItemChunk:
			if h.availability != "available" {
				return logicalUnavailable(h.availability)
			}
			ms, err := s.index.Members(p.ctx, h.logicalID)
			if err != nil {
				return err
			}
			if !h.sameColdMember(ms) {
				return logicalUnavailable("binding_changed")
			}
			return nil
		case proto.MethodSessionDialog:
			if !p.nativeDialogsEnabled() {
				return logicalUnavailable("negotiation_required")
			}
			return nil // actor checks subscription, live occurrence and binding epoch
		case proto.MethodSessionClose:
			return nil
		case proto.MethodSessionFork:
			return logicalUnavailable("unsupported_fork")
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
		v, err := s.index.Get(p.ctx, id)
		if err != nil {
			return err
		}

		if p.logical.Load() {
			switch method {
			case proto.MethodSessionSubscribe, proto.MethodSessionHistory, proto.MethodSessionItemChunk:
				v.Hidden = false
			}
		}
		if method == proto.MethodSessionDialog || p.routes.Load() && (method == proto.MethodSessionWorkerTranscript || method == proto.MethodSessionSubscribe || method == proto.MethodSessionHistory || method == proto.MethodSessionItemChunk) {
			ms, e := s.index.Members(p.ctx, id)
			if e != nil {
				return e
			}
			if len(ms) != 1 || s.legacyPath(ms[0]) == "" || v.Hidden {
				return logicalUnavailable("logical_session_required")
			}
			return nil
		}
		_, err = s.pureMember(p.ctx, v)
		return err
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
			return s.checkFileAccess(p.ctx, h.file)
		}
	}
	return nil
}
