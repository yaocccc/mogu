package pi

import (
	"errors"
	"os"
	"path/filepath"

	pisession "github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

// SessionPath checks a public file alias against this store, including the
// entire path up through the agent directory. Missing components are only
// allowed for creation; a symlink is never a missing component.
func (d *Driver) SessionPath(path string, missingOK bool) (string, error) {
	if !filepath.IsAbs(path) || filepath.Ext(path) != ".jsonl" {
		return "", &proto.Error{Code: proto.CodeBadRequest, Message: "expected absolute session .jsonl path"}
	}
	path = filepath.Clean(path)
	rel, err := filepath.Rel(d.DiscoveryNamespace(), path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", &proto.Error{Code: proto.CodeBadRequest, Message: "file outside sessions directory"}
	}
	if err := d.check(rel, missingOK); err != nil {
		if errors.Is(err, driver.ErrHistory) {
			return "", &proto.Error{Code: proto.CodeBadRequest, Message: "session path contains a link or non-regular component"}
		}
		// Keep the original filesystem error for the public file API.
		if e, ok := errors.AsType[*os.PathError](err); ok {
			return "", e
		}
		return "", err
	}
	return path, nil
}

// ReadFileHeader returns only the fields needed to authenticate an alias.
// The caller still has to probe the candidate key before resolving it.
func (d *Driver) ReadFileHeader(rel string) (id, cwd string, err error) {
	if !validRelative(rel) {
		return "", "", driver.ErrHistory
	}
	h, err := pisession.ReadHeader(filepath.Join(d.DiscoveryNamespace(), rel), "")
	return h.ID, h.Cwd, err
}

// InspectFileMutation derives the path from this instance's authenticated
// locator. The native inspector also requires a selection for that exact path.
func (d *Driver) InspectFileMutation(k driver.NativeKey, selected session.MutationIdentity) (session.FileMutation, error) {
	_, rel, err := d.locator(k)
	if err != nil {
		return nil, err
	}
	f, err := pisession.InspectSelectedMutationFile(filepath.Join(d.DiscoveryNamespace(), rel), k.ID, selected)
	if err != nil {
		return nil, err
	}
	return f, nil
}
