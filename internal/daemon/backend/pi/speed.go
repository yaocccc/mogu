package pi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/codexfast"
	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// Codex Fast mode, ported from pi-goui extensions/hostui (instance_mode.go,
// codex_fast.go). Each configured instance shares a desired level across its
// writers. Only the extension inside Pi can persist or apply that level.
var codexFastLevels = []string{"normal", "fast", "ultrafast"}

var SpeedTimeout = 10 * time.Second

type SpeedModes struct {
	mu       sync.Mutex
	dir      string
	level    string
	revision uint64
	unsaved  bool // chosen without a writer; one later writer saves it
	saving   bool
	watch    func(string, uint64)
	writers  map[*SpeedWriter]bool
}

// The writer gate serializes native changes through the prompt write, never
// through its acknowledgement. Actor reads and event delivery only need mu.
type SpeedWriter struct {
	m       *SpeedModes
	c       codexfast.Caller
	gate    sync.Mutex
	changed func()

	// Protected by m.mu, including membership in m.writers.
	state     codexfast.State
	absent    bool
	stale     bool
	uncertain bool // an unacknowledged mutation could still arrive on this writer
}

func NewSpeedModes(dir string) *SpeedModes {
	return &SpeedModes{dir: dir, level: readStartupLevel(dir), revision: 1, writers: map[*SpeedWriter]bool{}}
}

// readStartupLevel is the public read-only startup contract of codex-fast.json
// (pi-goui instance_mode.go): missing means normal, native booleans map to a
// level. Never invent a default for unreadable or unrecognized settings.
func readStartupLevel(dir string) string {
	if dir == "" {
		return ""
	}
	path := filepath.Join(dir, "codex-fast.json")
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "normal"
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var cfg struct {
		Level           json.RawMessage
		Fast, Ultrafast *bool
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &cfg) != nil {
		return ""
	}
	if cfg.Level != nil {
		var level string
		if json.Unmarshal(cfg.Level, &level) == nil && slices.Contains(codexFastLevels, level) {
			return level
		}
	} else if cfg.Fast != nil || cfg.Ultrafast != nil {
		if cfg.Ultrafast != nil && *cfg.Ultrafast {
			return "ultrafast"
		}
		if cfg.Fast != nil && *cfg.Fast {
			return "fast"
		}
		return "normal"
	}
	return ""
}

func (m *SpeedModes) State() (string, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.level, m.revision
}

func (m *SpeedModes) Watch(fn func(string, uint64)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.watch = fn
}

func (m *SpeedModes) Writer(c codexfast.Caller, changed func()) *SpeedWriter {
	w := &SpeedWriter{m: m, c: c, changed: changed}
	m.mu.Lock()
	m.writers[w] = true
	m.mu.Unlock()
	return w
}

func (w *SpeedWriter) Close() {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	delete(w.m.writers, w)
	w.state = codexfast.State{}
	w.stale = false
}

func (w *SpeedWriter) Effective() string {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	return w.state.Level
}

func (w *SpeedWriter) Levels() []string {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if w.uncertain {
		return nil
	}
	return slices.Clone(w.state.Levels)
}

// Busy is a point-in-time veto on a non-forced stop, never idle proof.
func (w *SpeedWriter) Busy() bool {
	if !w.gate.TryLock() {
		return true
	}
	w.gate.Unlock()
	return false
}

func (w *SpeedWriter) NeedsSync() bool {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	return w.stale
}

func (m *SpeedModes) changeLocked(level string) {
	if m.level == level {
		return
	}
	m.level = level
	m.revision++
	if m.watch != nil {
		m.watch(level, m.revision)
	}
	for w := range m.writers {
		if w.state.Available() && !w.uncertain {
			w.stale = true
			w.changed()
		}
	}
}

// A settings-saved fact proves a shared preference but not which earlier
// apply might still be in flight. Never certify a writer from this alone.
func (w *SpeedWriter) Saved(data json.RawMessage) {
	var v struct{ Level string }
	if json.Unmarshal(data, &v) != nil || !slices.Contains(codexFastLevels, v.Level) {
		return
	}
	m := w.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writers[w] && slices.Contains(w.state.Levels, v.Level) {
		m.unsaved = false
		m.changeLocked(v.Level)
		// An external save can restore an unchanged preference over a
		// turn override. The old actual value is no longer evidence.
		if !w.uncertain && w.state.Level != v.Level {
			w.state.Level, w.stale = "", true
			w.changed()
		}
	}
}

func definite(err error) bool {
	var ext *rpc.ExtensionError
	var rejected *rpc.ResponseError
	return errors.As(err, &ext) || errors.As(err, &rejected) || errors.Is(err, rpc.ErrExtensionUnavailable)
}

func (w *SpeedWriter) call(ctx context.Context, op func(context.Context, codexfast.Caller, string) (codexfast.State, error), level string) (codexfast.State, error) {
	ctx, cancel := context.WithTimeout(ctx, SpeedTimeout)
	defer cancel()
	return op(ctx, w.c, level)
}

// Set uses one already prepared writer, or chooses a level for the next
// writer. There is one save slot per instance, including deferred saves.
func (m *SpeedModes) Set(ctx context.Context, level string) error {
	if !slices.Contains(codexFastLevels, level) {
		return &proto.Error{Code: proto.CodeBadRequest, Message: "unknown speed"}
	}
	m.mu.Lock()
	if m.saving {
		m.mu.Unlock()
		return &proto.Error{Code: proto.CodeBusy, Message: "another speed change is in progress"}
	}
	if m.level == "" {
		m.mu.Unlock()
		return &proto.Error{Code: proto.CodeBackend, Message: "Codex startup default unknown"}
	}
	var writer *SpeedWriter
	for w := range m.writers {
		if !w.state.Available() {
			continue
		}
		if !slices.Contains(w.state.Levels, level) {
			m.mu.Unlock()
			return &proto.Error{Code: proto.CodeBadRequest, Message: "speed unavailable on a live writer"}
		}
		writer = w
	}
	if writer == nil {
		if m.level != level {
			m.unsaved = true
			m.changeLocked(level)
		}
		m.mu.Unlock()
		return nil
	}
	m.saving = true
	rev := m.revision
	m.mu.Unlock()

	writer.gate.Lock()
	defer writer.gate.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	defer func() { m.saving = false }()
	if !m.writers[writer] || rev != m.revision || !slices.Contains(writer.state.Levels, level) {
		return driver.ErrBusy
	}
	m.mu.Unlock()
	st, err := writer.call(ctx, codexfast.Set, level)
	m.mu.Lock()
	switch {
	case errors.Is(err, rpc.ErrExtensionUnavailable):
		writer.absent = true
		writer.invalidateLocked()
		return &proto.Error{Code: proto.CodeBackend, Message: "Cannot save Codex mode: capability unavailable"}
	case err != nil && definite(err):
		return &proto.Error{Code: proto.CodeBackend, Message: "Save Codex mode failed"}
	case err != nil:
		// A failed deferred save may have left this same choice pending.
		// It must not cause an automatic resend after an explicit timeout.
		if rev == m.revision && m.level == level {
			m.unsaved = false
		}
		writer.uncertain = true
		writer.invalidateLocked()
		return &proto.Error{Code: proto.CodeUnknown, Message: "Codex mode save outcome unknown; not retried"}
	case m.revision != rev && m.level != level:
		return driver.ErrBusy
	case st.Level != level:
		writer.invalidateLocked()
		return &proto.Error{Code: proto.CodeBackend, Message: "Save Codex mode returned another level"}
	}
	m.unsaved = false
	m.changeLocked(level)
	if m.writers[writer] {
		writer.state, writer.stale = st, false
		writer.changed()
	}
	return nil
}

func (w *SpeedWriter) invalidateLocked() {
	// Retain capability evidence for a late settings-saved fact, even
	// when the actual level can no longer be asserted.
	w.state.Level = ""
	if w.absent {
		w.state.Levels = nil
	}
	w.stale = false
	w.changed()
}

func (w *SpeedWriter) Acquire(ctx context.Context, override string) (func(), error) {
	w.gate.Lock()
	if err := w.prepare(ctx, override); err != nil {
		w.gate.Unlock()
		return nil, err
	}
	return w.gate.Unlock, nil
}

func (w *SpeedWriter) prepare(ctx context.Context, override string) error {
	m := w.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.writers[w] {
		return driver.ErrClosed
	}
	w.stale = false
	if w.uncertain {
		return driver.ErrUnavailable
	}
	if w.absent {
		if override != "" {
			return driver.ErrUnavailable
		}
		return nil
	}
	if m.level == "" {
		m.mu.Unlock()
		defaultLevel := readStartupLevel(m.dir)
		m.mu.Lock()
		if m.level == "" && defaultLevel != "" {
			m.changeLocked(defaultLevel)
		}
	}
	level, rev := m.level, m.revision
	if override != "" {
		level = override
	}
	if w.state.Available() && w.state.Level == level {
		return nil
	}
	save := m.unsaved && !m.saving && override == "" && !w.state.Available()
	if save {
		m.saving = true
		defer func() { m.saving = false }()
	}

	state := w.state
	m.mu.Unlock()
	if !state.Available() {
		q, cancel := context.WithTimeout(ctx, SpeedTimeout)
		var err error
		state, err = codexfast.Get(q, w.c)
		cancel()
		if err != nil {
			m.mu.Lock()
			if errors.Is(err, rpc.ErrExtensionUnavailable) && m.writers[w] {
				w.absent = true
				if override == "" {
					return nil
				}
			}
			return errors.New("cannot read writer speed")
		}
	}
	m.mu.Lock()
	if !m.writers[w] {
		return driver.ErrClosed
	}
	if m.revision != rev {
		// Only a read has occurred. Adopt the new preference now rather
		// than leaving a starting writer unprepared until the first send.
		rev = m.revision
		if override == "" {
			level = m.level
		}
		if m.unsaved && !m.saving && override == "" {
			save, m.saving = true, true
			defer func() { m.saving = false }()
		}
	}
	if level == "" || !slices.Contains(state.Levels, level) {
		return errors.New("writer does not support the requested speed")
	}
	m.mu.Unlock()
	var err error
	if save {
		state, err = w.call(ctx, codexfast.Set, level)
	}
	saved := save && err == nil && state.Level == level
	uncertain := save && err != nil && !definite(err)
	if !saved {
		if save {
			m.mu.Lock()
			if uncertain {
				m.unsaved = false
			}
			if !m.writers[w] || m.revision != rev {
				return driver.ErrBusy
			}
			m.mu.Unlock()
		}
		// Restore in memory even if a save failed. Only a definite failure
		// leaves the persistent write pending for another writer.
		state, err = w.call(ctx, codexfast.Apply, level)
	}
	m.mu.Lock()
	if (saved || uncertain) && rev == m.revision {
		m.unsaved = false
	}
	if !m.writers[w] {
		return driver.ErrClosed
	}
	if err != nil {
		w.uncertain = uncertain || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
		w.invalidateLocked()
		return errors.New("cannot restore writer speed")
	}
	w.state = state
	w.stale = rev != m.revision
	w.changed()
	if w.stale {
		return driver.ErrBusy
	}
	return nil
}
