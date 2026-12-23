package session

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

// MutationFile binds an explicit selector action to a validated native v3 file.
// It never creates, rewrites, migrates or follows a symlink. The UI reserves its
// path and closes its own writer before removal. Independent applications must
// still not edit this same history concurrently.
type MutationFile struct {
	path, id string
	info     os.FileInfo
	digest   [32]byte
}

type MutationIdentity = shared.MutationIdentity

// InspectSelectedMutationFile is InspectMutationFile bound to the identity
// captured at selection. A replacement, even a valid copy with the same
// session ID, is rejected. Native history is append-only, so the owned
// writer may have grown the selected file but can never have shrunk it.
func InspectSelectedMutationFile(path, expectedID string, selected MutationIdentity) (*MutationFile, error) {
	if !selected.CapturedFor(path) {
		return nil, errors.New("selected session file identity was not captured")
	}
	file, err := InspectMutationFile(path, expectedID)
	if err != nil {
		return nil, err
	}
	if !selected.Matches(file.info) {
		return nil, errors.New("selected session file was replaced; select it again")
	}
	return file, nil
}

func InspectMutationFile(path, expectedID string) (*MutationFile, error) {
	info, err := regularSessionPath(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > 512*1024*1024 {
		return nil, errors.New("session exceeds 512 MiB mutation validation limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New("session file changed while opening")
	}
	hash := sha256.New()
	r := bufio.NewReader(io.TeeReader(io.LimitReader(f, info.Size()+1), hash))
	out := &MutationFile{path: path, info: info}
	ids := map[string]bool{}
	var raw []byte
	for line := 0; ; line++ {
		raw, err = readLine(r, raw[:0], recordLimit, false)
		if len(raw) == 0 && errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("session must contain complete newline-terminated JSONL records: %w", err)
		}
		var e struct {
			Type, ID string
			Version  int
			ParentID *string `json:"parentId"`
		}
		if err = json.Unmarshal(raw, &e); err != nil {
			return nil, fmt.Errorf("invalid session record %d: %w", line+1, err)
		}
		if line == 0 {
			if e.Type != "session" || e.Version != 3 || e.ID == "" {
				return nil, errors.New("session mutation requires a native version 3 header")
			}
			out.id = e.ID
			if expectedID != "" && e.ID != expectedID {
				return nil, errors.New("selected session identity changed")
			}
		} else {
			if e.Type == "session" || e.Type == "" || e.ID == "" || ids[e.ID] {
				return nil, errors.New("invalid or duplicate native session entry")
			}
			if e.ParentID != nil && !ids[*e.ParentID] {
				return nil, errors.New("session entry references a missing parent")
			}
			ids[e.ID] = true
		}
	}
	if out.id == "" {
		return nil, errors.New("empty session file")
	}
	copy(out.digest[:], hash.Sum(nil))
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, errors.New("session changed during validation; retry")
	}
	return out, nil
}

// SameFile permits the owned RPC writer to finish appending before deletion,
// while rejecting replacement of the selected inode or native session ID.
func (f *MutationFile) SameFile(other *MutationFile) bool {
	return other != nil && f.path == other.path && f.id == other.id && os.SameFile(f.info, other.info)
}
func (f *MutationFile) unchanged() error {
	current, err := InspectMutationFile(f.path, f.id)
	if err != nil {
		return err
	}
	if !f.SameFile(current) || f.digest != current.digest {
		return errors.New("session changed since validation; retry")
	}
	return nil
}
func (f *MutationFile) Delete() error {
	if err := f.unchanged(); err != nil {
		return err
	}
	return os.Remove(f.path)
}
