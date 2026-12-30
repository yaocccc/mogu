package agy

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

const (
	disabledToolsEnv = "MOGU_AGY_DISABLED_TOOLS"
	hookName         = "mogu-tools"
	hookFile         = "hooks.json"
	hookLimit        = 1 << 20
)

//go:embed hooks.json
var toolHookTemplate []byte

// Confirmation checks the fixed destination without reading native config.
func (d *Driver) ToolHookPath() string {
	geminiDir, _ := d.acpStorageArgs()
	return filepath.Join(geminiDir, "config", hookFile)
}

func (d *Driver) ToolHookEnabled() bool {
	hook := d.ToolHookStatus()
	return hook.Installed && hook.Problem == ""
}

func (d *Driver) ToolHookStatus() proto.BackendToolHook {
	return d.readToolHooks().status
}

type toolHooks struct {
	status proto.BackendToolHook
	raw    []byte
	start  int // span to remove, including one adjacent comma if needed
	end    int
}

func (d *Driver) readToolHooks() toolHooks {
	path := d.ToolHookPath()
	dir := filepath.Dir(path)
	h := toolHooks{status: proto.BackendToolHook{Path: path, Problem: "unavailable"}}
	if !utf8.ValidString(path) || strings.ContainsFunc(path, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return h
	}
	if _, _, err := fsutil.CheckTrustedRoot(dir, true); err != nil {
		return h
	}
	raw, _, err := fsutil.ReadRootFile(dir, hookFile, hookLimit, func(info os.FileInfo) error {
		if info.Mode().Perm()&0022 != 0 {
			return fsutil.ErrUntrusted
		}
		return fsutil.RequireOwned(info)
	})
	if err == nil {
		h.raw = raw
		if !h.inspect() {
			return h
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return h
	}
	h.status.Problem = ""
	if python, err := exec.LookPath("python3"); err != nil || !filepath.IsAbs(python) {
		h.status.Problem = "runtime_missing"
	}
	return h
}

// Locate only our top-level entry. Keep the original order, number literals and
// formatting of other hooks, which may also be executed in declaration order.
func (h *toolHooks) inspect() bool {
	if fsutil.UniqueObjects(context.Background(), h.raw) != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(h.raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	first := true
	for dec.More() {
		start := int(dec.InputOffset())
		key, err := dec.Token()
		var raw json.RawMessage
		if err != nil || dec.Decode(&raw) != nil {
			return false
		}
		if strings.EqualFold(key.(string), hookName) {
			var want map[string]any
			var got any
			if key != hookName || json.Unmarshal(toolHookTemplate, &want) != nil || want[hookName] == nil ||
				json.Unmarshal(raw, &got) != nil || !reflect.DeepEqual(got, want[hookName]) {
				h.status.Problem = "conflict"
				return false
			}
			h.status.Installed = true
			h.start, h.end = start, int(dec.InputOffset())
			if first && dec.More() {
				h.end = int(dec.InputOffset()) + 1 // skip the following comma
			}
			return true
		}
		first = false
	}
	return true
}

func (h toolHooks) updated(install bool) []byte {
	if !install {
		return append(bytes.Clone(h.raw[:h.start]), h.raw[h.end:]...)
	}
	obj := bytes.TrimSpace(h.raw)
	if len(obj) == 0 || len(bytes.TrimSpace(obj[1:len(obj)-1])) == 0 {
		return toolHookTemplate
	}
	out := append(bytes.Clone(bytes.TrimSpace(obj[:len(obj)-1])), ',')
	return append(out, bytes.TrimSpace(toolHookTemplate)[1:]...)
}

// Only restore owner permissions stripped by umask on directories we create.
// A missing parent must be traversable before we can create the next component.
func makeHookDir(dir string) error {
	err := os.Mkdir(dir, 0700)
	if os.IsNotExist(err) {
		if err := makeHookDir(filepath.Dir(dir)); err != nil {
			return err
		}
		err = os.Mkdir(dir, 0700)
	}
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	info, _, err := fsutil.CheckTrustedRoot(dir, false)
	if err != nil || info.Mode().Perm() == 0700 {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Chmod(filepath.Base(dir), 0700)
}

// SetToolHook is only called for a confirmed action, never for a preference edit.
func (d *Driver) SetToolHook(install bool) (bool, error) {
	h := d.readToolHooks()
	if p := h.status.Problem; p != "" && !(p == "runtime_missing" && !install) {
		return false, fsutil.ErrUntrusted
	}
	if h.status.Installed == install {
		return false, nil
	}
	next := h.updated(install)
	if len(next) > hookLimit || !json.Valid(next) {
		return false, fsutil.ErrInvalidJSON
	}
	dir := filepath.Dir(h.status.Path)
	if err := makeHookDir(dir); err != nil {
		return false, err
	}
	info, _, err := fsutil.CheckTrustedRoot(dir, false)
	if err != nil {
		return false, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	lock, err := root.Open(".")
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if st, err := lock.Stat(); err != nil || !os.SameFile(info, st) {
		return false, fsutil.ErrUntrusted
	}
	// Serialize cooperating daemons without leaving a lock file in native config.
	if err := statefile.LockFor(lock, 2*time.Second); err != nil {
		return false, err
	}
	// The directory can move while waiting for the lock or staging the files.
	sameDir := func() bool {
		current, _, err := fsutil.CheckTrustedRoot(dir, false)
		return err == nil && os.SameFile(info, current)
	}
	if !sameDir() {
		return false, fsutil.ErrUntrusted
	}
	tmp := ".hooks-" + rand.Text() + ".tmp"
	if err := writeHookFile(root, tmp, next); err != nil {
		return false, err
	}
	defer root.Remove(tmp)
	if h.raw != nil {
		if err := writeHookFile(root, "hooks.json.mogu-"+rand.Text()+".bak", h.raw); err != nil {
			return false, err
		}
		if err := lock.Sync(); err != nil {
			return false, err
		}
	}
	// Recheck after staging: never knowingly replace a concurrent native edit.
	if current := d.readToolHooks(); current.status != h.status || !bytes.Equal(current.raw, h.raw) || !sameDir() {
		return false, fsutil.ErrUntrusted
	}
	if h.raw == nil {
		err = root.Link(tmp, hookFile) // exclusive creation, no clobber
	} else {
		err = root.Rename(tmp, hookFile)
	}
	if err != nil {
		return false, err
	}
	return true, lock.Sync()
}

func writeHookFile(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(name)
	}
	return err
}
