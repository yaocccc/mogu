package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

var _ driver.DraftStore = (*Driver)(nil)

// Only a leased draft needs a positive shutdown result before releasing its
// writer fence. An early exit cannot exclude detached writers.
type draftBinding struct{ *liveBinding }

func (b *draftBinding) Close() error {
	if err := b.binding.Close(); err != nil {
		return err
	}
	if b.guard.drift.Load() {
		// Identity loss forbids using this draft. It is not failure to
		// reap the process and must not fence unrelated new sessions.
		b.d.FenceDraft(b.src.Key)
	}
	b.d.active.CompareAndDelete(b.src.Key, b.liveBinding)
	return nil
}

func (d *Driver) FenceDraft(key driver.NativeKey) { d.suspect.Store(key, struct{}{}) }

// FenceFile binds an unconfirmed direct exit to the originally opened
// inode, not whatever may have taken its place during shutdown.
func (d *Driver) FenceFile(path, id string, selected os.FileInfo) {
	rel, err := filepath.Rel(d.root, path)
	if err != nil || !validRelative(rel) || selected == nil {
		return
	}
	if k, err := d.key(rel, id, selected); err == nil {
		d.suspect.Store(k, struct{}{})
	}
}

func (d *Driver) MutationFenced(k driver.NativeKey) bool {
	_, unsafe := d.suspect.Load(k)
	return unsafe
}

func (d *Driver) InspectDraft(ctx context.Context, k driver.NativeKey, cwd string) (driver.Metadata, bool, error) {
	return d.inspectDraft(ctx, k, cwd, nil)
}

// InspectDraftLeaf checks the caller's authenticated live selection against
// disk without querying Pi. Only InspectDraft may default to the disk tip.
func (d *Driver) InspectDraftLeaf(ctx context.Context, k driver.NativeKey, cwd, leaf string) (driver.Metadata, bool, error) {
	return d.inspectDraft(ctx, k, cwd, &leaf)
}

func (d *Driver) inspectDraft(ctx context.Context, k driver.NativeKey, cwd string, leaf *string) (driver.Metadata, bool, error) {
	ready, err := d.checkDraft(ctx, k, cwd, leaf, false)
	if err != nil {
		return driver.Metadata{}, false, err
	}
	return driver.Metadata{Key: k, CWD: cwd}, ready, nil
}

func (d *Driver) DiscardEmptyDraft(ctx context.Context, k driver.NativeKey, cwd string) error {
	_, err := d.checkDraft(ctx, k, cwd, nil, true)
	return err
}

func (d *Driver) checkDraftVersion(rel string, selected os.FileInfo) error {
	if err := d.check(rel, false); err != nil {
		return err
	}
	st, err := os.Lstat(filepath.Join(d.root, rel))
	if err != nil || !st.Mode().IsRegular() || !SingleLink(st) || !session.SameFileVersion(selected, st) {
		return driver.ErrHistory
	}
	return nil
}

// The caller owns the creation response and serializes writer shutdown with
// disposal. Never infer either ownership or readiness from discovery.
func (d *Driver) checkDraft(ctx context.Context, k driver.NativeKey, cwd string, leaf *string, discard bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, rel, err := d.locator(k)
	if err != nil || strings.TrimSpace(k.ID) == "" || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return false, driver.ErrHistory
	}
	v, active := d.active.Load(k)
	if _, unsafe := d.suspect.Load(k); unsafe {
		return false, driver.ErrHistory
	}
	if active {
		if discard {
			return false, driver.ErrBusy
		}
		b := v.(*liveBinding)
		if b.cwd != cwd || b.guard.drift.Load() || b.check(ctx) != nil || b.guard.disk() != nil {
			return false, driver.ErrHistory
		}
	}
	f, st, err := d.openFile(rel)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if !SingleLink(st) || !d.matches(k, rel, k.ID, st) || discard && st.Size() > 256<<10 {
		return false, driver.ErrHistory
	}
	var mutation *session.MutationFile
	ready := false
	if st.Size() != 0 {
		if discard {
			// Pin the v3 file and its digest before checking every branch.
			mutation, err = session.InspectSelectedMutationFile(f.Name(), k.ID, session.SelectedMutationIdentity(f.Name(), st))
			if err != nil {
				return false, driver.ErrHistory
			}
		}
		ready, err = draftHistory(ctx, f, st.Size(), k.ID, cwd, leaf, discard)
		if err != nil {
			return false, err
		}
	} else if leaf != nil && *leaf != "" {
		return false, driver.ErrHistory
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// A zero-byte file has no on-disk ID. A different ID must not bypass
	// the writer fence on the same selected inode and locator.
	if discard || (!active && st.Size() == 0) {
		busy := false
		d.active.Range(func(key, _ any) bool {
			busy = key.(driver.NativeKey).Discriminator == k.Discriminator
			return !busy
		})
		if busy {
			return false, driver.ErrBusy
		}
	}
	if err := d.checkDraftVersion(rel, st); err != nil {
		return false, err
	}
	if !discard {
		return ready, nil
	}
	if mutation != nil {
		return false, mutation.Delete() // revalidates the path, inode, ID and digest
	}
	return false, os.Remove(f.Name())
}

// Native identity fields must be unambiguous. In particular, don't let a
// second (even case-aliased) ID or role silently replace the first one.
type draftText string

func (v *draftText) UnmarshalJSON(raw []byte) error {
	if *v != "" || json.Unmarshal(raw, (*string)(v)) != nil || strings.TrimSpace(string(*v)) == "" {
		return driver.ErrHistory
	}
	return nil
}

// Use draftField by value so encoding/json calls the decoder even for
// null. A second occurrence, including a case alias, must
// never clear an owner, replace a branch link or merge two messages.
type draftField[T any] struct {
	value T
	set   bool
}

func (v *draftField[T]) UnmarshalJSON(raw []byte) error {
	if v.set {
		return driver.ErrHistory
	}
	v.set = true
	return json.Unmarshal(raw, &v.value)
}

func draftHistory(ctx context.Context, f *os.File, size int64, id, cwd string, leaf *string, discard bool) (bool, error) {
	// A complete JSON value without its record terminator may still be in flight.
	var last [1]byte
	if _, err := f.ReadAt(last[:], size-1); err != nil || last[0] != '\n' {
		return false, driver.ErrHistory
	}
	r := bufio.NewReaderSize(io.LimitReader(f, size), int(min(size, 64<<10)))
	raw, err := r.ReadSlice('\n')
	var h struct {
		Type, ID, Cwd draftText
		Version       draftField[*int]
		ParentSession draftField[string]
		PiGouiFork    draftField[*session.ForkProvenance]
		Message       json.RawMessage
	}
	if err != nil || json.Unmarshal(raw, &h) != nil || h.Type != "session" || string(h.ID) != id || filepath.Clean(string(h.Cwd)) != cwd {
		return false, driver.ErrHistory
	}
	if v := h.Version.value; v != nil && *v != 3 || h.ParentSession.value != "" || h.PiGouiFork.value != nil || h.Message != nil {
		return false, driver.ErrHistory
	}
	if _, err := r.Peek(1); err == io.EOF && (leaf == nil || *leaf == "") {
		return false, nil
	}
	var span driver.Span
	if leaf != nil {
		if *leaf == "" { // Empty Through would silently select the disk tip.
			return false, driver.ErrHistory
		}
		span.Through = *leaf
	}
	// PrepareSpans projects only top-level conversation on the active branch.
	// Check even the entries it won't project: a sibling may contain history.
	seen := make(map[string]bool)
	verify := func(id string, raw []byte) error {
		var e draftEntry
		if json.Unmarshal(raw, &e) != nil || e.ParentID.value != "" && !seen[e.ParentID.value] || !e.valid(discard) {
			return driver.ErrHistory
		}
		seen[id] = true
		return nil
	}
	head := session.Header{Type: "session", ID: id, Cwd: string(h.Cwd)}
	rows, err := (session.SnapshotPreparation{}).PrepareSpans(ctx, head, f.Name(), r, []driver.Span{span}, session.SpanOptions{Verify: verify})
	return err == nil && len(rows[0].History.Records) > 0, err
}

type draftEntry struct {
	Type, ID, Provider, ModelID, ThinkingLevel draftText
	ParentID, ParentToolCallID                 draftField[string]
	Name                                       draftField[*string]
	Message                                    draftField[draftMessage]
}

type draftMessage struct {
	Role             draftText
	ParentToolCallID draftField[string]
	Content          draftContent
}

// Keep the original raw content for validation without another JSON parse.
type draftContent json.RawMessage

func (c *draftContent) UnmarshalJSON(raw []byte) error {
	if *c != nil {
		return driver.ErrHistory
	}
	return (*json.RawMessage)(c).UnmarshalJSON(raw)
}

func (e *draftEntry) valid(discard bool) bool {
	if e.Type == "" || e.Type != "message" && e.Message.set {
		return false
	}
	// Only known settings entries are disposable, regardless of branch.
	switch e.Type {
	case "model_change":
		return e.Provider != "" && e.ModelID != ""
	case "thinking_level_change":
		return e.ThinkingLevel != ""
	case "session_info":
		return e.Name.value != nil
	}
	if discard || e.Type != "message" {
		return !discard
	}
	m := e.Message.value
	if m.Role == "" {
		return false
	}
	if m.Role != "user" && m.Role != "assistant" {
		return true
	}
	if len(m.Content) > 0 && m.Content[0] == '"' {
		return true
	}
	var blocks []struct{ Type draftText }
	if json.Unmarshal(m.Content, &blocks) != nil || blocks == nil {
		return false
	}
	for _, b := range blocks {
		if b.Type == "" {
			return false
		}
	}
	return true
}
