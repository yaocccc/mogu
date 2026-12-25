package codex

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
)

// Codex dialog-display predicate. History export uses the shared handoff policy.
var sensitive = regexp.MustCompile(`(?i)(password|passphrase|passwd|credential|api[ _-]?key|private[ _-]?key|secret|authorization|bearer|\btoken\s*[:=]|access[ _-]?token|refresh[ _-]?token|session[ _-]?cookie|ssh-(?:rsa|ed25519)|seed phrase|mnemonic|-----BEGIN|://[^\s/]+@|[A-Za-z0-9+/=_-]{32,}|\b(?:sk-|gh[pousr]_|xox[baprs]-)|密码|密钥|口令|助记词|凭据)`)

type fileScope struct{ summary string }

type pendingDialog struct {
	id         string // current public token in b.dialogs; guarded by mu
	scope      *fileScope
	answered   bool // guarded by mu; receipt grace replaces UI deadline after reply
	req        *rpc.Request
	q          question
	form       *questionnaire.Form // non-nil for item/tool/requestUserInput; guarded by mu
	turn, item string
	deadline   time.Time
	timer      *time.Timer
}

type asyncDialog struct {
	id         string // current public token in b.asyncDialogs; guarded by mu
	spec       *asyncInputSpec
	form       *questionnaire.Form
	turn, item string
	submitting bool // guarded by mu; prevents concurrent double submission
}

func decodeStrict(raw json.RawMessage, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil
}

// A future approval envelope may carry additional scope or grant semantics.
// It must not look like an understood, narrower prompt.
func decodeRequest(method string, raw json.RawMessage, p *params) bool {
	if len(raw) > 64<<10 {
		return false
	}
	fields := map[string]string{"item/commandExecution/requestApproval": "approvalId availableDecisions command commandActions cwd environmentId kind networkApprovalContext proposedExecpolicyAmendment proposedNetworkPolicyAmendments reason startedAtMs", "item/fileChange/requestApproval": "grantRoot reason startedAtMs", "item/permissions/requestApproval": "cwd environmentId permissions reason startedAtMs", "item/tool/requestUserInput": "autoResolutionMs isBlocking questions"}
	known, ok := fields[method]
	if !ok {
		return false
	}
	allow := strings.Fields("threadId turnId itemId " + known)
	var obj map[string]json.RawMessage
	if native.DecodeUnique(context.Background(), raw, &obj) != nil {
		return false
	}
	for k := range obj {
		if !slices.Contains(allow, k) {
			return false
		}
	}
	// Native managed-network requests omit (or null) all command fields.
	if raw := obj["networkApprovalContext"]; raw != nil && string(raw) != "null" {
		for _, key := range []string{"command", "cwd", "commandActions", "proposedExecpolicyAmendment"} {
			if field := obj[key]; field != nil && string(field) != "null" {
				return false
			}
		}
	}
	if method == "item/tool/requestUserInput" {
		return decodeStrict(raw, p)
	}
	return json.Unmarshal(raw, p) == nil
}

func (q question) canApproveOnce() bool {
	return q.mcp == nil && q.userInput == nil && (q.method == "confirm" || q.method == "select" && q.deny != "" && len(q.options) == 3)
}

func (b *binding) request(ev rpc.Event) bool {
	var p params
	id := rand.Text() // never expose/reuse the JSON-RPC request identifier
	q, e := question{}, unsupported
	b.mu.Lock()
	var scope *fileScope
	if ev.Method == "mcpServer/elicitation/request" {
		q, e = b.mcpApproval(ev.Params, &p)
	} else if decodeRequest(ev.Method, ev.Params, &p) {
		var summary string
		if ev.Method == "item/fileChange/requestApproval" {
			scope = b.files[p.ItemID]
			if scope != nil {
				summary = scope.summary
			}
		}
		q, e = ask(ev.Method, p, summary)
	}
	good := e == nil && !b.closed && !b.unknown && p.ThreadID == b.src.Key.ID && b.active == p.TurnID && len(b.dialogs) < 32
	ttl := 5 * time.Minute
	if ms := p.AutoResolutionMS; ms != nil && *ms < uint64(ttl.Milliseconds()) {
		ttl = time.Duration(*ms) * time.Millisecond
	}
	d := &pendingDialog{id: id, req: ev.Request, q: q, turn: p.TurnID, item: p.ItemID, deadline: ev.Request.ReceivedAt().Add(ttl), scope: scope}
	if b.ackCtx != nil {
		good = good && b.ackCtx.Err() == nil
		sendLimit, _ := b.ackCtx.Deadline()
		// Leave time to decline at expiry and receive the correlated ACK even
		// when the caller supplied a deadline shorter than the native dialog.
		reserve := min(b.ackWait, 5*time.Second, time.Until(sendLimit)/4)
		if limit := sendLimit.Add(-reserve); limit.Before(d.deadline) {
			d.deadline = limit
		}
	}
	remaining := time.Until(d.deadline)
	good = good && remaining > 0 && d.req.Pending()
	var promptEv driver.Event
	if good {
		timeoutMS := int((remaining + time.Millisecond - 1) / time.Millisecond)
		if q.userInput != nil {
			d.form = q.userInput.newForm()
			promptEv = d.form.Prompt(id, d.turn, d.item, "", timeoutMS, false)
		}
		b.dialogs[id] = d
		b.signal()
		d.timer = time.AfterFunc(remaining, func() {
			b.mu.Lock()
			curID := d.id
			b.mu.Unlock()
			if curID == "" {
				return
			}
			ctx, cancel := ioctx()
			defer cancel()
			_ = b.Answer(ctx, driver.Answer{Source: b.src, ID: curID, TurnID: d.turn, ItemID: d.item, Cancelled: true}) // never an implicit grant
		})
	}
	b.mu.Unlock()
	if !good {
		ctx, cancel := ioctx()
		defer cancel()
		e = ev.Request.Reject(ctx, -32601)
		// A disconnected writer cannot answer a queued request. Keep
		// draining its tail, but never mask a partial write (ErrUnknown).
		return e == nil || errors.Is(e, rpc.ErrStale) || e == rpc.ErrClosed && b.c.Err() == rpc.ErrClosed
	}
	if d.form != nil {
		return b.publish(promptEv)
	}
	var approval string
	if q.canApproveOnce() {
		approval = strings.TrimSuffix(strings.TrimPrefix(ev.Method, "item/"), "/requestApproval")
	}
	return b.publish(driver.Event{Kind: driver.ApprovalRequested, ItemID: d.item, TurnID: d.turn, Dialog: &driver.Dialog{ID: id, CanApproveOnce: q.canApproveOnce(), ApprovalType: approval, Reason: p.Reason, Title: q.title, Question: cmp.Or(q.message, q.title), Message: q.message, Method: q.method, Options: slices.Clone(q.options), TimeoutMS: int((remaining + time.Millisecond - 1) / time.Millisecond)}})
}
func (b *binding) endDialog(id string, d *pendingDialog) bool {
	b.mu.Lock()
	d.timer.Stop()
	delete(b.dialogs, id)
	if d.id == id {
		d.id = ""
	}
	b.replyGrace()
	b.mu.Unlock()
	return b.publish(driver.Event{Kind: driver.ApprovalEnded, ItemID: d.item, TurnID: d.turn, Dialog: &driver.Dialog{ID: id}})
}

func (b *binding) resolved(nativeID json.RawMessage) bool {
	b.mu.Lock()
	var id string
	var found *pendingDialog
	for key, d := range b.dialogs {
		if d.req.MatchesID(nativeID) {
			id, found = key, d
			break
		}
	}
	b.mu.Unlock()
	if found == nil {
		return true
	}
	return b.endDialog(id, found)
}
func (b *binding) openAsyncQuestion(turn, itemID string, raw json.RawMessage) bool {
	var qs []asyncQuestion
	if json.Unmarshal(raw, &qs) != nil {
		return true
	}
	spec, err := parseAsyncQuestions(qs)
	if err != nil {
		return true
	}
	id := rand.Text()
	b.mu.Lock()
	if b.closed || b.unknown || b.active != turn || len(b.asyncDialogs) >= 32 {
		b.mu.Unlock()
		return true
	}
	form := spec.newForm()
	promptEv := form.Prompt(id, turn, itemID, "", 0, false)
	d := &asyncDialog{id: id, spec: spec, form: form, turn: turn, item: itemID}
	maputil.Put(&b.asyncDialogs, id, d)
	b.mu.Unlock()
	return b.publish(promptEv)
}

func (b *binding) clearAsyncDialogsLocked() []driver.Event {
	if len(b.asyncDialogs) == 0 {
		return nil
	}
	ended := make([]driver.Event, 0, len(b.asyncDialogs))
	for id, d := range b.asyncDialogs {
		d.id = ""
		ended = append(ended, driver.Event{
			Kind:   driver.ApprovalEnded,
			TurnID: d.turn,
			ItemID: d.item,
			Dialog: &driver.Dialog{ID: id},
		})
	}
	clear(b.asyncDialogs)
	return ended
}

func (b *binding) Answer(ctx context.Context, a driver.Answer) error {
	action, err := b.AnswerAction(ctx, a)
	if err != nil {
		return err
	}
	if action != nil {
		if action.Finish != nil {
			action.Finish(false)
		}
		return errors.Join(driver.ErrAnswerNotWritten, unsupported)
	}
	return nil
}

func (b *binding) AnswerAction(ctx context.Context, a driver.Answer) (*driver.SteerAction, error) {
	if strings.HasPrefix(a.ID, "mcp:") {
		return nil, b.answerMCP(ctx, a)
	}
	b.mu.Lock()
	async := b.asyncDialogs[a.ID]
	d := b.dialogs[a.ID]
	isForm := d != nil && d.form != nil
	b.mu.Unlock()
	if async != nil {
		if a.Source != b.src || async.turn != a.TurnID || async.item != a.ItemID {
			return nil, driver.ErrNotFound
		}
		return b.answerAsyncUserInput(ctx, a, async)
	}
	if d == nil || a.Source != b.src || d.turn != a.TurnID || d.item != a.ItemID {
		return nil, driver.ErrNotFound
	}
	if isForm {
		return nil, b.answerUserInput(ctx, a, d)
	}
	return nil, b.answerApproval(ctx, a, d)
}

func (b *binding) answerAsyncUserInput(ctx context.Context, a driver.Answer, d *asyncDialog) (*driver.SteerAction, error) {
	b.mu.Lock()
	if b.closed || b.asyncDialogs[a.ID] != d || d.submitting {
		b.mu.Unlock()
		return nil, driver.ErrNotFound
	}
	if !a.Cancelled && (b.unknown || b.active != d.turn) {
		b.mu.Unlock()
		return nil, driver.ErrNotFound
	}
	if err := d.form.Validate(&a); err != nil {
		b.mu.Unlock()
		return nil, errors.Join(driver.ErrAnswerNotWritten, unsupported)
	}
	if !a.Cancelled && ctx.Err() != nil {
		b.mu.Unlock()
		return nil, errors.Join(driver.ErrAnswerNotWritten, ctx.Err())
	}
	step, answers := d.form.Advance(&a)
	switch step {
	case questionnaire.StepContinue, questionnaire.StepFreeText:
		oldID := a.ID
		nextID := rand.Text()
		delete(b.asyncDialogs, oldID)
		d.id = nextID
		b.asyncDialogs[nextID] = d
		nextEv := d.form.Prompt(nextID, d.turn, d.item, "", 0, step == questionnaire.StepFreeText)
		endEv := driver.Event{Kind: driver.ApprovalEnded, TurnID: d.turn, ItemID: d.item, Dialog: &driver.Dialog{ID: oldID}}
		b.queueDialogEventsLocked(endEv, nextEv)
		b.mu.Unlock()
		return nil, nil
	case questionnaire.StepCancel:
		delete(b.asyncDialogs, a.ID)
		d.id = ""
		endEv := driver.Event{Kind: driver.ApprovalEnded, TurnID: d.turn, ItemID: d.item, Dialog: &driver.Dialog{ID: a.ID}}
		b.queueDialogEventsLocked(endEv)
		b.mu.Unlock()
		return nil, nil
	}
	var draftForm *questionnaire.Form
	var retryDlg *driver.Dialog
	if len(d.spec.items) == 1 && len(answers) == 1 && len(answers[0]) > 0 {
		cur := d.form.Current().Dialog
		freeText := cur != nil && cur.Questionnaire == nil && cur.Method == "input"
		draftForm = d.spec.newFormWithDraft(answers[0])
		retryDlg = draftForm.Prompt(a.ID, d.turn, d.item, "", 0, freeText).Dialog
	}
	if b.sending || len(b.dialogs) > 0 {
		if draftForm != nil {
			d.form = draftForm
		}
		b.mu.Unlock()
		return &driver.SteerAction{Retry: retryDlg}, errors.Join(driver.ErrAnswerNotWritten, driver.ErrBusy)
	}
	token := a.ID
	turn, item := d.turn, d.item
	text := d.spec.formatAnswers(answers)
	d.submitting = true
	b.mu.Unlock()
	var finishOnce sync.Once
	finish := func(consumed bool) {
		finishOnce.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.asyncDialogs[token] != d {
				return
			}
			if !consumed {
				d.submitting = false
				if draftForm != nil {
					d.form = draftForm
				}
				return
			}
			delete(b.asyncDialogs, token)
			d.id = ""
			b.queueDialogEventsLocked(driver.Event{
				Kind:   driver.ApprovalEnded,
				TurnID: turn,
				ItemID: item,
				Dialog: &driver.Dialog{ID: token},
			})
		})
	}
	return &driver.SteerAction{TurnID: turn, Text: text, Retry: retryDlg, Finish: finish}, nil
}

func (b *binding) answerApproval(ctx context.Context, a driver.Answer, d *pendingDialog) error {
	value, confirmed, cancelled := a.Value, a.Confirmed, a.Cancelled
	q := d.q
	// Mogu trust never requests a native policy change or session grant.
	// Use the same payload and scope checks as an explicit one-time answer.
	invalidGrant := a.ApproveOnce && (!q.canApproveOnce() || value != nil || confirmed != nil || cancelled)
	if a.ApproveOnce && !invalidGrant {
		if q.method == "confirm" {
			confirmed = &a.ApproveOnce
		} else {
			value = &q.options[1] // commandApproval's one-time option
		}
	}
	var result any
	var invalid bool
	switch q.method {
	case "confirm":
		invalid = value != nil || a.Answer != nil || a.Page != nil || cancelled != (confirmed == nil)
		yes := !cancelled && confirmed != nil && *confirmed
		if q.mcp != nil {
			// Omit _meta entirely: neither session nor permanent trust.
			switch {
			case yes:
				result = map[string]any{"action": "accept", "content": map[string]any{}}
			case cancelled:
				result = map[string]any{"action": "cancel", "content": nil}
			default:
				result = map[string]any{"action": "decline", "content": nil}
			}
		} else if q.permission != nil {
			var p any = map[string]any{}
			if yes {
				p = q.permission
			}
			result = map[string]any{"permissions": p, "scope": "turn"}
		} else {
			dec := cmp.Or(q.deny, "decline")
			if yes {
				dec = "accept"
			}
			result = map[string]any{"decision": dec}
		}
	case "select":
		invalid = confirmed != nil || a.Answer != nil || a.Page != nil || cancelled != (value == nil) || q.deny == ""
		decision := q.deny
		if !invalid && !cancelled {
			switch slices.Index(q.options, *value) {
			case 0: // deny
			case 1:
				decision = "accept"
			case 2:
				decision = "acceptForSession"
			default:
				invalid = true
			}
		}
		result = map[string]any{"decision": decision}
	default:
		invalid = true
	}
	current := func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return !b.closed && b.dialogs[a.ID] == d && (cancelled ||
			!b.unknown && b.active == d.turn && time.Now().Before(d.deadline) &&
				(d.scope == nil || b.files[d.item] == d.scope) &&
				(q.mcp == nil || b.mcp.calls[d.item] == q.mcp))
	}
	if invalid || invalidGrant {
		// Local validation precedes the write gate. Keep the occurrence
		// actionable if the user can still supply a corrected answer.
		if current() && d.req.Pending() {
			return errors.Join(driver.ErrAnswerNotWritten, unsupported)
		}
		return driver.ErrNotFound
	}
	return b.writeDialogReply(ctx, a, d, result, cancelled, (d.scope != nil || q.mcp != nil) && !cancelled && confirmed != nil && *confirmed, current)
}

func (b *binding) answerUserInput(ctx context.Context, a driver.Answer, d *pendingDialog) error {
	cancelled := a.Cancelled
	current := func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return !b.closed && b.dialogs[a.ID] == d && (cancelled ||
			!b.unknown && b.active == d.turn && time.Now().Before(d.deadline))
	}
	b.mu.Lock()
	if b.closed || b.dialogs[a.ID] != d {
		b.mu.Unlock()
		return driver.ErrNotFound
	}
	if !cancelled && (b.unknown || b.active != d.turn || !time.Now().Before(d.deadline)) {
		b.mu.Unlock()
		return driver.ErrNotFound
	}
	if err := d.form.Validate(&a); err != nil {
		pending := d.req.Pending()
		b.mu.Unlock()
		if pending {
			return errors.Join(driver.ErrAnswerNotWritten, unsupported)
		}
		return driver.ErrNotFound
	}
	step, answers := d.form.Advance(&a)
	switch step {
	case questionnaire.StepContinue, questionnaire.StepFreeText:
		remaining := time.Until(d.deadline)
		if remaining <= 0 || !d.req.Pending() {
			b.mu.Unlock()
			return driver.ErrNotFound
		}
		oldID := a.ID
		nextID := rand.Text()
		delete(b.dialogs, oldID)
		d.id = nextID
		b.dialogs[nextID] = d
		nextEv := d.form.Prompt(nextID, d.turn, d.item, "", int((remaining+time.Millisecond-1)/time.Millisecond), step == questionnaire.StepFreeText)
		endEv := driver.Event{Kind: driver.ApprovalEnded, TurnID: d.turn, ItemID: d.item, Dialog: &driver.Dialog{ID: oldID}}
		b.queueDialogEventsLocked(endEv, nextEv)
		b.mu.Unlock()
		return nil
	}
	spec := d.q.userInput
	b.mu.Unlock()

	var result map[string]any
	if step == questionnaire.StepCancel {
		result = map[string]any{"answers": map[string]any{}}
	} else {
		result = map[string]any{"answers": spec.encodeAnswers(answers)}
	}
	return b.writeDialogReply(ctx, a, d, result, cancelled, false, current)
}

func (b *binding) writeDialogReply(ctx context.Context, a driver.Answer, d *pendingDialog, result any, cancelled, fenced bool, current func() bool) error {
	// Keep the native deadline through the event fence, write gate and
	// actual pipe write. The expiry handler still needs to send a denial.
	if !cancelled {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, d.deadline)
		defer cancel()
	}
	check := func() error {
		if !current() {
			return driver.ErrNotFound
		}
		if err := b.d.scope.Check(b.src.Key); err != nil {
			return err
		}
		// Scope validation can block on the filesystem. Recheck the deadline
		// before the transport atomically consumes the native occurrence.
		if !current() {
			return driver.ErrNotFound
		}
		return nil
	}
	var e error
	if fenced {
		if call := d.q.mcp; call != nil {
			b.mu.Lock()
			if call.accepting != nil {
				b.mu.Unlock()
				return driver.ErrNotFound
			}
			call.accepting = make(chan struct{})
			b.mu.Unlock()
			defer func() {
				b.mu.Lock()
				close(call.accepting)
				call.accepting = nil
				b.mu.Unlock()
			}()
		}
		for {
			if e = b.drain(ctx); e != nil {
				break
			}
			b.mu.Lock()
			fence := b.processed
			b.mu.Unlock()
			e = d.req.ReplyAtFence(ctx, result, check, fence)
			if !errors.Is(e, rpc.ErrEventsPending) {
				break
			}
		}
	} else {
		e = d.req.ReplyChecked(ctx, result, check)
	}
	if errors.Is(e, rpc.ErrStale) || errors.Is(e, driver.ErrNotFound) {
		return driver.ErrNotFound
	}
	// The drain and gate can return a context error before a write.
	// Once a pipe write starts, the transport reports a transport error.
	if e != nil && ctx.Err() != nil && errors.Is(e, ctx.Err()) {
		if !current() || !d.req.Pending() || !time.Now().Before(d.deadline) {
			return driver.ErrNotFound
		}
		return errors.Join(driver.ErrAnswerNotWritten, e)
	}
	if e != nil {
		b.mu.Lock()
		b.unknown = true
		b.signal()
		b.mu.Unlock()
		return errors.Join(driver.ErrDeliveryUnknown, e)
	}
	b.mu.Lock()
	if d.q.mcp != nil {
		d.q.mcp.approved = fenced
	}
	d.answered = true
	b.replyGrace()
	b.mu.Unlock()
	return nil
}

// Called only by the event pump. Every update is a new version, including
// edits to diff content that leave the displayed path list unchanged.
func (b *binding) setFile(turn, item string, scope *fileScope) bool {
	b.mu.Lock()
	if scope == nil {
		delete(b.files, item)
	} else {
		b.files[item] = scope
	}
	stale := make(map[string]*pendingDialog)
	for id, d := range b.dialogs {
		if d.scope != nil && d.turn == turn && d.item == item {
			stale[id] = d
		}
	}
	b.mu.Unlock()
	for id, d := range stale {
		ctx, cancel := ioctx()
		err := b.Answer(ctx, driver.Answer{Source: b.src, ID: id, TurnID: turn, ItemID: item, Cancelled: true})
		cancel()
		if err != nil && !errors.Is(err, driver.ErrNotFound) {
			return false
		}
		if !b.endDialog(id, d) {
			return false
		}
	}
	return true
}

var (
	_ driver.Responder       = (*binding)(nil)
	_ driver.ActionResponder = (*binding)(nil)
)
