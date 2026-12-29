package pi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

func (d *Driver) Fork(ctx context.Context, req driver.ForkRequest) (driver.ForkResult, error) {
	return d.fork(ctx, req, nil)
}

func (b *binding) Fork(ctx context.Context, req driver.ForkRequest) (driver.ForkResult, error) {
	if req.Key != b.src.Key || req.CWD != b.cwd {
		return driver.ForkResult{}, driver.ErrHistory
	}
	return b.d.fork(ctx, req, b)
}

func (d *Driver) forkOwner(ctx context.Context, key driver.NativeKey, b *binding) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, unsafe := d.suspect.Load(key); unsafe {
		return driver.ErrHistory
	}
	owner, active := d.active.Load(key)
	if b == nil {
		if active {
			return driver.ErrBusy
		}
		return nil
	}
	if err := b.check(ctx); err != nil {
		return err
	}
	if owner != b || b.guard.drift.Load() {
		return driver.ErrHistory
	}
	if b.c.Err() != nil {
		return driver.ErrClosed
	}
	return nil
}

// Both the selected source and the independent child must be native v3
// files. Keep the same header bound and rooted open as storage reads.
func (d *Driver) forkHeader(rel, id, cwd string) (session.Header, os.FileInfo, error) {
	f, st, err := d.openFile(rel)
	if errors.Is(err, os.ErrPermission) {
		return session.Header{}, nil, errors.New("unreadable fork source")
	}
	if err != nil {
		return session.Header{}, nil, safeBindingError(err)
	}
	defer f.Close()
	if !shared.SingleLink(st) {
		return session.Header{}, nil, driver.ErrHistory
	}
	h, err := readForkHeader(bufio.NewReaderSize(f, 64<<10), id, cwd)
	return h, st, err
}

func readForkHeader(r *bufio.Reader, id, cwd string) (session.Header, error) {
	raw, err := r.ReadSlice('\n')
	var h struct {
		Type, ID, Cwd draftText
		Version       draftField[int]
		ParentSession draftField[string]
		MoguFork      draftField[*session.ForkProvenance]
	}
	if err != nil || json.Unmarshal(raw, &h) != nil || h.Type != "session" || h.Version.value != 3 || string(h.ID) != id || filepath.Clean(string(h.Cwd)) != cwd {
		return session.Header{}, driver.ErrHistory
	}
	return session.Header{Type: string(h.Type), ID: string(h.ID), Cwd: string(h.Cwd), ParentSession: h.ParentSession.value, Fork: h.MoguFork.value}, nil
}

type forkTree struct {
	LeafID         draftText
	Entries        draftField[[]json.RawMessage]
	MoguIncomplete bool
}

type forkProof struct {
	*session.ForkPlan
	chain    map[string][sha256.Size]byte
	diskLeaf string // only a cold source selects the physical tip
	info     os.FileInfo
	digest   []byte
}

// A repeated terminal reason or tool owner must not turn a failed or
// pending reply into a completed one. Check before digest normalization.
func validForkEntry(raw []byte) bool {
	var e struct {
		draftEntry
		Message draftField[struct {
			draftMessage
			StopReason, ToolCallID draftField[string]
		}]
	}
	if json.Unmarshal(raw, &e) != nil {
		return false
	}
	e.draftEntry.Message = draftField[draftMessage]{e.Message.value.draftMessage, e.Message.set}
	return e.valid(false)
}

func (d *Driver) prepareFork(ctx context.Context, req driver.ForkRequest, path string, st os.FileInfo, b *binding) (*forkProof, error) {
	var snapshot json.RawMessage
	var err error
	if b == nil {
		snapshot, err = session.ReadForkSource(path, req.Key.ID, st)
		if err != nil {
			return nil, driver.ErrHistory
		}
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := b.verify(ctx); err != nil {
			return nil, safeBindingError(err)
		}
		snapshot, err = rpcEntries(ctx, b.c)
		if err != nil {
			return nil, safeBindingError(err)
		}
	}
	var tree forkTree
	if json.Unmarshal(snapshot, &tree) != nil || tree.MoguIncomplete || tree.LeafID == "" {
		return nil, driver.ErrHistory
	}
	if b != nil {
		for _, raw := range tree.Entries.value {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !validForkEntry(raw) {
				return nil, driver.ErrHistory
			}
		}
	}
	chain, err := branchDigests(ctx, string(tree.LeafID), tree.Entries.value)
	if err != nil {
		return nil, safeBindingError(err)
	}
	if _, onBranch := chain[req.Displayed.Through]; !onBranch {
		return nil, driver.ErrHistory
	}
	plan, err := session.PrepareFork(req.Entry, snapshot)
	if err != nil {
		return nil, driver.ErrHistory
	}
	proof := &forkProof{ForkPlan: plan, chain: chain}
	if b == nil {
		proof.diskLeaf = string(tree.LeafID)
	}
	if err := d.verifyForkPrefix(ctx, req, proof); err != nil {
		return nil, err
	}
	if b != nil {
		if err := b.verify(ctx); err != nil {
			return nil, safeBindingError(err)
		}
	}
	// Only a cut before another user requires a completed reply. Copying
	// the entire conversation requires the actor to confirm it is idle.
	if review := plan.Review(); review.NextUserID != "" && !review.ReplyCompleted {
		return nil, driver.ErrForkIncompleteReply
	}
	return proof, nil
}

// Prove both the displayed ancestry and everything to be copied against
// the same descriptor. A later live turn need not have been flushed.
func (d *Driver) verifyForkPrefix(ctx context.Context, req driver.ForkRequest, proof *forkProof) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, rel, err := d.locator(req.Key)
	if err != nil {
		return err
	}
	f, st, err := d.openFile(rel)
	if err != nil {
		return safeBindingError(err)
	}
	defer f.Close()
	if !shared.SingleLink(st) || !d.matches(req.Key, rel, req.Key.ID, st) {
		return driver.ErrHistory
	}
	sum := sha256.New()
	if proof.info != nil {
		// Size and mtime alone do not exclude an in-place replacement
		// during actor validation. Recheck bytes, not just the stamp.
		if shared.SameFileVersion(proof.info, st) {
			if _, err := io.CopyN(sum, f, st.Size()); err != nil || !bytes.Equal(sum.Sum(nil), proof.digest) {
				return driver.ErrHistory
			}
			return safeBindingError(d.checkDraftVersion(rel, st))
		}
		// Only a later live turn may append. Re-prove the same prefix,
		// never select another branch or repeat the RPC.
		if proof.diskLeaf != "" || proof.Review().NextUserID == "" || st.Size() <= proof.info.Size() {
			return driver.ErrHistory
		}
	}
	r := bufio.NewReaderSize(io.TeeReader(io.LimitReader(f, st.Size()), sum), 64<<10)
	h, err := readForkHeader(r, req.Key.ID, req.CWD)
	if err != nil {
		return err
	}
	verify := func(id string, raw []byte) error {
		if want, ok := proof.chain[id]; ok {
			if !validForkEntry(raw) {
				return driver.ErrHistory
			}
			if got, err := entryDigest(raw); err != nil || got != want {
				return driver.ErrHistory
			}
		}
		return nil
	}
	spans := []driver.Span{req.Displayed, {Through: proof.Review().LeafID}}
	if proof.diskLeaf != "" {
		spans[1] = driver.Span{} // confirm the cold tip, not merely its continued existence
	}
	rows, err := (session.SnapshotPreparation{}).PrepareSpans(ctx, h, f.Name(), r, spans, session.SpanOptions{Verify: verify})
	if err != nil {
		return safeBindingError(err)
	}
	if proof.diskLeaf != "" && rows[1].History.Through != proof.diskLeaf {
		return driver.ErrHistory
	}
	if !slices.ContainsFunc(rows[0].History.Records, func(r driver.Record) bool { return r.ID == req.Entry && r.Role == "user" }) {
		return driver.ErrHistory
	}
	proof.info, proof.digest = st, sum.Sum(nil)
	return safeBindingError(d.checkDraftVersion(rel, st))
}

func (d *Driver) fork(ctx context.Context, req driver.ForkRequest, b *binding) (driver.ForkResult, error) {
	var none driver.ForkResult
	_, rel, err := d.locator(req.Key)
	if err != nil || !filepath.IsAbs(req.CWD) || filepath.Clean(req.CWD) != req.CWD || strings.TrimSpace(req.Entry) == "" ||
		req.Displayed.After != "" || req.Displayed.Through == "" || req.Displayed.Fingerprint == "" || req.Validate == nil {
		return none, driver.ErrHistory
	}
	if err := d.forkOwner(ctx, req.Key, b); err != nil {
		return none, err
	}
	_, st, err := d.forkHeader(rel, req.Key.ID, req.CWD)
	if err != nil {
		return none, err
	}
	if !d.matches(req.Key, rel, req.Key.ID, st) {
		return none, driver.ErrHistory
	}
	path := filepath.Join(d.root, rel)
	proof, err := d.prepareFork(ctx, req, path, st, b)
	if err != nil {
		return none, err
	}
	if err := d.forkOwner(ctx, req.Key, b); err != nil {
		return none, err
	}
	review := proof.Review()
	if err := req.Validate(ctx, review.NextUserID == ""); err != nil {
		return none, err
	}
	if err := d.verifyForkPrefix(ctx, req, proof); err != nil {
		return none, err
	}
	if err := d.forkOwner(ctx, req.Key, b); err != nil {
		return none, err
	}
	child, err := proof.PersistNumbered(ctx, d.cfg.AgentDir, path, req.Key.ID, req.CWD, req.Name)
	if err != nil {
		if errors.Is(err, session.ErrForkNotWritten) {
			return none, safeBindingError(err)
		}
		return none, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
	meta, ok := d.verifyFork(ctx, child, path, req, proof)
	if !ok || d.verifyForkPrefix(ctx, req, proof) != nil || ctx.Err() != nil {
		return none, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
	out := driver.ForkResult{Metadata: meta, Name: child.Name, Turn: review.Turn}
	for id := range req.TrackUsers {
		if _, copied := proof.chain[id]; copied {
			out.CopiedUsers = append(out.CopiedUsers, id)
		}
	}
	return out, nil
}

// Verify the new file, not just the plan's in-memory origin. Each copied
// entry must follow its original parent, ending in exactly one new title.
func (d *Driver) verifyFork(ctx context.Context, child session.Fork, source string, req driver.ForkRequest, proof *forkProof) (driver.Metadata, bool) {
	var none driver.Metadata
	review := proof.Review()
	want := session.ForkProvenance{Version: 1, SourceID: req.Key.ID, UserEntryID: req.Entry, CutoffEntryID: review.LeafID, Turn: review.Turn}
	rel, err := filepath.Rel(d.root, child.Path)
	if err != nil || child.ID == "" || child.ID == want.SourceID || filepath.Dir(child.Path) != filepath.Dir(source) || ctx.Err() != nil {
		return none, false
	}
	h, info, err := d.forkHeader(rel, child.ID, req.CWD)
	if err != nil || os.SameFile(proof.info, info) || h.Cwd != req.CWD || h.ParentSession != source || h.Fork == nil || *h.Fork != want {
		return none, false
	}
	raw, err := session.ReadForkSource(child.Path, child.ID, info)
	var tree forkTree
	if err != nil || json.Unmarshal(raw, &tree) != nil || tree.MoguIncomplete || len(tree.Entries.value) < 2 {
		return none, false
	}
	parent := ""
	for i, raw := range tree.Entries.value {
		var e struct{ Type, ID, ParentID, Name string }
		if ctx.Err() != nil || !validForkEntry(raw) || json.Unmarshal(raw, &e) != nil || e.ParentID != parent {
			return none, false
		}
		original, copied := proof.chain[e.ID]
		if i == len(tree.Entries.value)-1 {
			if copied || e.ID == "" || e.ID != string(tree.LeafID) || parent != want.CutoffEntryID || e.Type != "session_info" || e.Name != child.Name {
				return none, false
			}
		} else {
			sum, err := entryDigest(raw)
			if err != nil || !copied || sum != original {
				return none, false
			}
		}
		parent = e.ID
	}
	key, err := d.key(rel, h.ID, info)
	if err != nil || d.checkDraftVersion(rel, info) != nil {
		return none, false
	}
	return driver.Metadata{Key: key, CWD: h.Cwd}, true
}
