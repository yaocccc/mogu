package daemon

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// nativeFileStore is granted only by fileStore at assembly, not by a
// structural type assertion. Offline reads do not require a healthy writer.
type nativeFileStore interface {
	DiscoveryNamespace() string
	DiscoveryFingerprint(context.Context) (string, error)
	ProbeMetadata(context.Context, driver.NativeKey) error
	SessionPath(path string, missingOK bool) (string, error)
	ReadFileHeader(rel string) (id, cwd string, err error)
	FileKey(rel, id string, st os.FileInfo) (driver.NativeKey, error)
	InspectFileMutation(driver.NativeKey, session.MutationIdentity) (session.FileMutation, error)
	RelativeFile(driver.NativeKey) string
	MatchesFile(driver.NativeKey, os.FileInfo) bool
	HistorySelection(driver.NativeKey) os.FileInfo
	MutationFenced(driver.NativeKey) bool
	CreatedLease(driver.NativeKey, string, string) (string, error)
	PreviewFile(string) (proto.ModelsPreviewResult, error)
	PreviewCWD(string) proto.ModelsPreviewResult
}

func (s *Server) primaryFileInstance() (driver.Instance, nativeFileStore, bool) {
	if s.backends == nil {
		return driver.Instance{}, nil, false
	}
	// Aliases follow configuration order, not writer health or the default route.
	for _, i := range s.backends.Instances() {
		if d := fileStore(i.Driver); d != nil {
			return i, d, true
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
	i, d, ok := s.primaryFileInstance()
	if !ok {
		return v, m, logicalUnavailable("not_primary_store")
	}
	path, err := d.SessionPath(file, false)
	if err != nil {
		return v, m, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return v, m, err
	}
	if !session.SingleLink(st) {
		return v, m, logicalUnavailable("unverified_identity")
	}
	root := d.DiscoveryNamespace()
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return v, m, logicalUnavailable("unverified_identity")
	}
	id, cwd, err := d.ReadFileHeader(rel)
	if err != nil {
		if pending, e := s.index.ReservedPathPending(ctx, i.Kind, root, rel); e != nil {
			return v, m, e
		} else if pending {
			return v, m, logicalUnavailable("identity_pending")
		}
		return v, m, err
	}
	key, err := d.FileKey(rel, id, st)
	if err != nil || key.Kind != i.Kind || key.Namespace != root {
		return v, m, logicalUnavailable("unverified_identity")
	}
	m = catalog.Member{Instance: i.ID, Availability: "available", Key: key}
	if err = d.ProbeMetadata(ctx, m.Key); err != nil {
		return v, m, err
	}
	v, err = s.index.Resolve(ctx, m.Key)
	if errors.Is(err, sql.ErrNoRows) {
		meta := driver.Metadata{Key: m.Key, CWD: cwd}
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
	if err == nil && cwd != v.RawCWD && (v.CWD == "" || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != v.CWD) {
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
func (h *handle) matchesNativeFile(key driver.NativeKey) bool {
	i, d, ok := h.s.primaryFileInstance()
	return ok && i.ID == h.coldMember.Instance && i.Kind == key.Kind &&
		h.state.ID == key.ID && h.selected != nil && d.MatchesFile(key, h.selected)
}

// primaryFilePath returns a candidate only for the primary store. Open and
// mutation paths revalidate its ownership before use.
func (s *Server) primaryFilePath(m catalog.Member) string {
	i, d, ok := s.primaryFileInstance()
	if !ok || i.ID != m.Instance || m.Key.Kind != i.Kind || m.Key.Namespace != d.DiscoveryNamespace() {
		return ""
	}
	rel := d.RelativeFile(m.Key)
	if rel == "" {
		return ""
	}
	return filepath.Join(d.DiscoveryNamespace(), rel)
}
func (s *Server) hasFileAlias(v catalog.Logical, ms []catalog.Member) bool {
	return len(ms) == 1 && !v.Hidden && s.primaryFilePath(ms[0]) != ""
}
func (h *handle) sameColdMember(ms []catalog.Member) bool {
	return len(ms) == 1 && h.coldMember == ms[0]
}

func readsHistory(method string) bool {
	return method == proto.MethodSessionSubscribe || method == proto.MethodSessionHistory ||
		method == proto.MethodSessionItemChunk || method == proto.MethodFSPreview
}

// A file alias grants access only while it still names the selected member.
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
	fileSearch := method == proto.MethodFSFiles && h.file != ""
	s.mu.Lock()
	id, creation := h.logicalID, h.creation
	s.mu.Unlock()
	if creation != nil {
		// An unbound reservation isn't an alias or a general-purpose handle.
		if (p != creation.creator && method != proto.MethodSessionSubscribe) || method == proto.MethodSessionOpen || method == proto.MethodSessionFork {
			return logicalUnavailable("identity_pending")
		}
		if reading || fileSearch {
			return nil // request checks the live draft identity before using its cwd
		}
	}
	if (reading || fileSearch) && h.availability != "available" {
		return logicalUnavailable(h.availability)
	}
	switch {
	case reading:
		ms, err := s.index.Members(ctx, id)
		if err != nil {
			return err
		}
		if !h.sameColdMember(ms) {
			return logicalUnavailable("binding_changed")
		}
		return nil
	case fileSearch, method == proto.MethodSessionWorkerTranscript && h.file != "" && creation == nil:
		row, err := s.index.Get(ctx, id)
		if err != nil {
			return err
		}
		ms, err := s.index.Members(ctx, id)
		if err != nil {
			return err
		}
		if !s.hasFileAlias(row, ms) || !h.sameColdMember(ms) ||
			fileSearch && !s.index.SelectionApplied(ctx, id, ms[0].Key) {
			return logicalUnavailable("logical_session_required")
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
