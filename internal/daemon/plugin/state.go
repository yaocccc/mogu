package plugin

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"unicode/utf8"

	lua "github.com/yuin/gopher-lua"
)

// State is opt-in, one private JSON object per plugin. It is kept outside
// plugins/ so the data directory cannot shadow a plugin entry point.
const stateDirectory = "plugin-data"
const maxStateBytes = 64 << 10

var errState = errors.New("invalid, unsafe or unwritable plugin state")

// Only the VM's worker (or its unpublished setup) touches this snapshot.
// A callback sees its own staged writes. Readers never share Lua tables.
type pluginState struct {
	dir, id          string
	loaded, writable bool
	data, pending    []byte
}

func (s *pluginState) root(create bool) (*os.Root, error) {
	info, err := os.Lstat(s.dir)
	if err != nil || !safe(info) || !info.IsDir() || !validID.MatchString(s.id) {
		return nil, errState
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, errState
	}
	defer root.Close()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		return nil, errState
	}
	st, err := root.Lstat(stateDirectory)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, os.ErrNotExist
		}
		if err = root.Mkdir(stateDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, errState
		}
		st, err = root.Lstat(stateDirectory)
	}
	if err != nil || !st.IsDir() || !safe(st) || st.Mode().Perm() != 0700 {
		return nil, errState
	}
	data, err := root.OpenRoot(stateDirectory)
	if err != nil {
		return nil, errState
	}
	if opened, err := data.Stat("."); err != nil || !os.SameFile(st, opened) || opened.Mode().Perm() != 0700 {
		data.Close()
		return nil, errState
	}
	return data, nil
}

func (s *pluginState) current(root *os.Root) ([]byte, error) {
	b, err := readPluginFile(root, s.id+".json", true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || len(b) == 0 || len(b) > maxStateBytes {
		return nil, errState
	}
	return b, nil
}

func (s *pluginState) read() (map[string]any, error) {
	if !s.loaded {
		root, err := s.root(false)
		if err == nil {
			defer root.Close()
			s.data, err = s.current(root)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errState
		}
	}
	b := s.data
	if s.pending != nil {
		b = s.pending
	}
	var obj map[string]any
	if b != nil {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		obj, _ = configValue(d, 0).(map[string]any)
		if _, err := d.Token(); err != io.EOF || obj == nil || !utf8.Valid(b) {
			return nil, errState
		}
	}
	s.loaded = true
	return obj, nil
}

func (v *vm) stateAPI() *lua.LTable {
	L, s := v.L, &v.state
	api := L.NewTable()
	api.RawSetString("read", L.NewFunction(func(L *lua.LState) int {
		obj, err := s.read()
		if err != nil || L.GetTop() != 0 {
			L.RaiseError("cannot read plugin state")
		}
		t, err := jsonTable(L, obj)
		if err != nil {
			L.RaiseError("invalid plugin state")
		}
		L.Push(t)
		return 1
	}))
	api.RawSetString("save", L.NewFunction(func(L *lua.LState) int {
		if !s.writable || L.GetTop() != 1 {
			L.RaiseError("state.save requires one object in a command or event")
		}
		// Even a write-only plugin must not replace an invalid file.
		if !s.loaded {
			if _, err := s.read(); err != nil {
				L.RaiseError("cannot read plugin state")
			}
		}
		b, err := encodePostJSON(L.Get(1))
		if err != nil || len(b) > maxStateBytes || b[0] != '{' {
			L.RaiseError("invalid plugin state")
		}
		s.pending = b
		return 0
	}))
	return api
}

// Called after a successful render and under the lifecycle gate. Compare
// the original bytes so a damaged or replaced file is never overwritten.
func (s *pluginState) commit(ctx context.Context) error {
	root, err := s.root(true)
	if err != nil {
		return errState
	}
	defer root.Close()
	prev, err := s.current(root)
	if err != nil || !bytes.Equal(prev, s.data) {
		return errState
	}
	if bytes.Equal(s.data, s.pending) {
		return nil
	}
	name := "." + s.id + "-" + rand.Text()
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errState
	}
	defer root.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(s.pending)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || ctx.Err() != nil || root.Rename(name, s.id+".json") != nil {
		return errState
	}
	s.data = s.pending
	return nil
}
