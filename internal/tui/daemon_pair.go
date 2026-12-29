package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// The "+ Add daemon" form pairs this client with a remote daemon the way the
// host offers it: the host runs `mogud --pair`, which shows a short-lived
// 43-character PIN (and a share link). The form takes the address (or the
// pasted link), the PIN and an optional name. Submitting opens a separate
// pairing connection (client.PairDaemon); the daemon answers with a check
// code that both sides show, and only after the host approves that code does
// the same connection carry the device credential. Only then do we save
// the pairing and switch workspaces. No master token is read or sent. The
// PIN is shown only in its field, not in messages or logs. The credential is
// never displayed. Links are split locally: query and fragment never
// leave this process.

const pairTag = "daemon-pair"

// pairFunc is client.PairDaemon (replaced in tests).
type pairFunc func(ctx context.Context, address, invite, label string, onPending func(check string)) (string, error)

const (
	pairFieldAddress = iota
	pairFieldPIN
	pairFieldName
	pairFields
)

const (
	pairIdle       = iota
	pairConnecting // the pairing connection is being set up
	pairPending    // the check code is shown; waiting for the host
)

const (
	// minPairFieldW keeps the full pairing form usable on narrow panes; below
	// it the popup falls back to compactPopup.
	minPairFieldW = 8
	// pairWaitLimit bounds one attempt on this side; the host's PIN window
	// is at most as long, so the countdown never promises more time.
	pairWaitLimit = 2 * time.Minute
)

type daemonPairForm struct {
	values  [pairFields]string // address and name while their field is not focused
	pin     string             // validated by proto.ValidPairInvite; never truncated or stripped
	focus   int
	message string // a fixed text: never the input
	failed  bool

	phase   int
	check   string
	address string // what the running attempt pairs with
	name    string
	gen     uint64
	cancel  context.CancelFunc
	events  chan pairEvent

	// Box-relative rows and button cells of the last frame, for clicks.
	rows               [pairFields]int
	buttonRow          int
	submitX0, submitX1 int
	closeX0, closeX1   int
}

// pairEvent reports the pending check code, then the outcome, of one attempt.
type pairEvent struct {
	form       *daemonPairForm
	gen        uint64
	check      string
	credential string
	err        error
	final      bool
}

func (f *daemonPairForm) busy() bool { return f.phase != pairIdle }

// stop cancels a running attempt; its late result is discarded by gen.
func (f *daemonPairForm) stop() {
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	f.phase, f.check = pairIdle, ""
}

// waitPair delivers the next event of an attempt.
func (m *Model) waitPair(ch <-chan pairEvent) tea.Cmd {
	if m.pairWait != nil {
		return m.pairWait(ch)
	}
	return func() tea.Msg { return <-ch }
}

// reapPairing cancels an attempt whose form is gone, whatever removed it:
// Esc, a click elsewhere, a disconnect that cleared every popup.
func (m *Model) reapPairing() {
	f := m.pairing
	if f == nil {
		return
	}
	if p := m.findPopup(pairTag); p != nil && p.stash == f {
		return
	}
	f.stop()
	m.pairing = nil
}

// openPairForm opens the form with an address (may be empty) and an
// optional fixed message; with an address the PIN field is focused.
func (m *Model) openPairForm(address, message string) {
	if m.findPopup(pairTag) != nil {
		return
	}
	f := &daemonPairForm{message: message}
	f.values[pairFieldAddress] = address
	p := newPopup(kindInput, m.tr("Add daemon", "添加 daemon"))
	p.tag, p.stash, p.hasEdit = pairTag, f, true
	p.cancel = func(m *Model) tea.Cmd { f.stop(); m.openDaemonMenuAt(1 << 30); return nil }
	m.push(p)
	focus := render.Variant(address != "", pairFieldPIN, pairFieldAddress)
	f.focus = -1
	m.focusPair(p, f, focus)
}

// focusPair moves the focus. p.edit provides the focused field's cursor
// and paste handling.
func (m *Model) focusPair(p *popup, f *daemonPairForm, i int) {
	if f.focus >= 0 && f.focus != i {
		m.pairTakeLink(p, f, p.edit.Value())
	}
	if f.focus == pairFieldAddress || f.focus == pairFieldName {
		f.values[f.focus] = p.edit.Value()
	}
	f.focus = (i + pairFields) % pairFields
	p.edit = m.newFieldEditor()
	if f.focus == pairFieldPIN {
		p.edit.SetValue(f.pin)
	} else {
		p.edit.SetValue(f.values[f.focus])
	}
	p.edit.Area.Focus()
}

func (f *daemonPairForm) setPIN(p *popup, pin string) {
	f.pin = pin
	if f.focus == pairFieldPIN {
		p.edit.SetValue(pin)
	}
}

// pairValue is a text field's current value.
func (f *daemonPairForm) value(p *popup, i int) string {
	if f.focus == i {
		return p.edit.Value()
	}
	return f.values[i]
}

// splitInvite parses an address or share link locally. It accepts
// ws(s)://host[:port]/path with an optional "pin" in the query or fragment,
// a Web UI link https://…/#daemon=<ws address>&pin=<invite>, or a built-in
// Web link https://host[:port]/#pin=<invite>. It returns
// the address without query or fragment and the PIN, if any. Anything else
// with a query or fragment is refused, so nothing but the bare address is
// ever dialed.
func splitInvite(raw string) (address, pin string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", true
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Opaque != "" {
		return "", "", false
	}
	scheme := strings.ToLower(u.Scheme)
	query, qerr := url.ParseQuery(u.RawQuery)
	frag, ferr := url.ParseQuery(u.EscapedFragment())
	if qerr != nil || ferr != nil || u.ForceQuery {
		return "", "", false
	}
	switch scheme {
	case "ws", "wss":
		for _, values := range []url.Values{query, frag} {
			for key := range values {
				if key != "pin" {
					return "", "", false
				}
			}
		}
		pins := append(query["pin"], frag["pin"]...)
		if len(pins) > 1 || (len(pins) == 1 && !proto.ValidPairInvite(pins[0])) {
			return "", "", false
		}
		if len(pins) == 1 {
			pin = pins[0]
		}
		if u.RawQuery == "" && u.Fragment == "" && !strings.HasSuffix(s, "#") {
			return s, pin, true
		}
		bare := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}
		return bare.String(), pin, true
	case "http", "https":
		base, hash, _ := strings.Cut(s, "#")
		pin = frag.Get("pin")
		if _, ok := endpoint.ParseAddress(base); !ok || len(frag["pin"]) != 1 || !proto.ValidPairInvite(pin) {
			return "", "", false
		}
		if !frag.Has("daemon") {
			if (u.Path != "" && u.Path != "/") || hash != "pin="+pin {
				return "", "", false
			}
			return strings.Replace(scheme, "http", "ws", 1) + "://" + u.Host + "/ws", pin, true
		}
		inner := frag.Get("daemon")
		d, ok := endpoint.ParseAddress(inner)
		if len(frag) != 2 || len(frag["daemon"]) != 1 || !ok || (d.Scheme != "ws" && d.Scheme != "wss") {
			return "", "", false
		}
		return inner, pin, true
	}
	if strings.ContainsAny(s, "?#") {
		return "", "", false
	}
	return s, "", true
}

// Parse a pasted link before inserting it: it replaces both fields, even
// when the cursor is in the middle of a previous invite.
func (m *Model) pastePair(p *popup, f *daemonPairForm, text string) tea.Cmd {
	f.failed, f.message = false, ""
	if m.pairTakeLink(p, f, text) {
		return nil
	}
	if f.focus == pairFieldPIN {
		if f.pin == "" {
			text = strings.TrimSpace(text)
		}
		text = strings.ReplaceAll(text, "\n", " ")
	}
	cmd := p.edit.Update("", tea.PasteMsg{Content: text})
	if f.focus == pairFieldPIN {
		f.pin = p.edit.Value()
	}
	return cmd
}

// pairTakeLink consumes a whole paste or a finished field, never a typed
// prefix. Even an invalid link replaces the previous invite.
func (m *Model) pairTakeLink(p *popup, f *daemonPairForm, text string) bool {
	addressLink := f.focus == pairFieldAddress && (strings.ContainsAny(text, "?#") ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "http"))
	pinLink := f.focus == pairFieldPIN && strings.Contains(text, "://")
	if !addressLink && !pinLink {
		return false
	}
	addr, pin, ok := splitInvite(text)
	if !ok || pin == "" {
		f.setPIN(p, "")
		p.edit.SetValue("")
		f.failed, f.message = true, m.tr("Unrecognised invite link: cleared", "无法识别的邀请链接，已清空")
		return true
	}
	f.values[pairFieldAddress] = addr
	if f.focus == pairFieldAddress {
		p.edit.SetValue(addr)
	}
	f.setPIN(p, pin)
	f.failed, f.message = false, m.tr("PIN filled in from the invite link", "已从邀请链接填入 PIN")
	return true
}

// Pairing fields accept ordinary text even when it is bound to a menu
// action. Both the hint and the key handler use canonical binding names.
func pairTextChord(chord string) bool {
	key := strings.TrimPrefix(chord, "shift+")
	return key == "space" || utf8.RuneCountInString(key) == 1
}

func (m *Model) pairActionKey(fallback string, actions ...string) string {
	for _, action := range actions {
		for _, chord := range m.opts.Keys.Keys(action) {
			if chord != "" && !pairTextChord(chord) {
				return keyName(chord)
			}
		}
	}
	return keyName(fallback)
}

func (m *Model) daemonPairKey(p *popup, f *daemonPairForm, k tea.KeyPressMsg, ch string) tea.Cmd {
	if pairTextChord(ch) {
		ch = "" // bypass action lookup; pass the original key to the editor
	}
	match := m.opts.Keys.Matcher(ch)
	if ch == "escape" || match("tui.select.cancel") {
		return m.cancelPair(p, f)
	}
	if f.busy() {
		return nil // the fields are locked while pairing
	}
	switch {
	case ch == "shift+tab" || match("tui.select.up"):
		m.focusPair(p, f, f.focus-1)
		return nil
	case ch == "tab" || match("tui.input.tab") || match("tui.select.down"):
		m.focusPair(p, f, f.focus+1)
		return nil
	case match("tui.input.submit") || match("tui.select.confirm"):
		return m.submitPair(p, f)
	case match("tui.input.newLine"):
		return nil
	case ch == "up":
		m.focusPair(p, f, f.focus-1)
		return nil
	case ch == "down":
		m.focusPair(p, f, f.focus+1)
		return nil
	case ch == "enter":
		return m.submitPair(p, f)
	}
	before := p.edit.Value()
	cmd := p.edit.Update(m.opts.Keys.EditorAction(ch, false), k)
	if v := p.edit.Value(); v != before {
		f.failed, f.message = false, ""
		if f.focus == pairFieldPIN {
			f.pin = v
		}
	}
	return cmd
}

// cancelPair closes an idle form, or stops a running attempt for another try.
func (m *Model) cancelPair(p *popup, f *daemonPairForm) tea.Cmd {
	if !f.busy() {
		return m.closePopup(p)
	}
	f.stop()
	p.hasEdit = true
	if m.pairing == f {
		m.pairing = nil
	}
	p.deadline = time.Time{}
	f.failed, f.message = false, m.tr("Pairing cancelled", "已取消配对")
	return nil
}

// pairLabel names this device for the host's approval prompt.
func pairLabel() string {
	label := "mogu TUI"
	if host, err := os.Hostname(); err == nil {
		host = strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) || unicode.Is(unicode.Cf, r) || (unicode.IsSpace(r) && r != ' ') {
				return -1
			}
			return r
		}, line(host))
		if host = strings.TrimSpace(host); host != "" {
			label += " · " + host
		}
	}
	if r := []rune(label); len(r) > 60 {
		label = strings.TrimSpace(string(r[:60]))
	}
	return label
}

// pairProblem focuses a field and shows a fixed message.
func (m *Model) pairProblem(p *popup, f *daemonPairForm, field int, msg string) tea.Cmd {
	f.failed, f.message = true, msg
	m.reloadPair(p, f, field)
	return nil
}

// reloadPair focuses field with the stored values, dropping what p.edit
// holds (already saved, or replaced by a cleaned value).
func (m *Model) reloadPair(p *popup, f *daemonPairForm, field int) {
	f.focus = -1
	m.focusPair(p, f, field)
}

// submitPair validates the form locally and starts one attempt.
func (m *Model) submitPair(p *popup, f *daemonPairForm) tea.Cmd {
	if f.busy() {
		return nil
	}
	if m.pairTakeLink(p, f, p.edit.Value()) {
		return nil // show the parsed target before asking for confirmation
	}
	m.focusPair(p, f, f.focus) // keep the focused field's text
	addr := strings.TrimSpace(f.values[pairFieldAddress])
	f.values[pairFieldAddress] = addr
	if addr == "" {
		return m.pairProblem(p, f, pairFieldAddress, m.tr("Enter the daemon's address", "请填写 daemon 地址"))
	}
	if key := config.DaemonAliasKey(addr, false); m.opts.DaemonLocal && key != "" && key == config.DaemonAliasKey(m.daemonURL, false) {
		return m.pairProblem(p, f, pairFieldAddress, m.tr("This is the local daemon: it is already connected over the private local channel, no pairing needed",
			"这是本机 daemon：已通过本地私有通道连接，无需配对"))
	}
	if _, err := client.PairingURL(addr); err != nil {
		return m.pairProblem(p, f, pairFieldAddress, m.tr("Use wss://, or ws:// only to this machine's loopback or a private IPv4 address (10/8, 172.16/12, 192.168/16); no credentials, query or fragment",
			"请使用 wss://（ws:// 仅限本机回环地址或私网 IPv4 地址：10/8、172.16/12、192.168/16），不能含凭据、查询参数或片段"))
	}
	if _, err := config.ValidateDaemonProfile(addr, "", "-"); err != nil {
		return m.pairProblem(p, f, pairFieldAddress, m.tr("Invalid daemon address", "daemon 地址无效"))
	}
	name := strings.TrimSpace(f.values[pairFieldName])
	if _, err := config.ValidateDaemonProfile(addr, name, "-"); err != nil {
		return m.pairProblem(p, f, pairFieldName, m.tr("Names have at most 40 characters, without control or formatting characters",
			"名称最多 40 个字符，不能含控制或格式字符"))
	}
	if !proto.ValidPairInvite(f.pin) {
		return m.pairProblem(p, f, pairFieldPIN, m.tr(
			fmt.Sprintf("Enter the %d-character PIN shown by mogud --pair", proto.PairInviteLen),
			fmt.Sprintf("请输入 mogud --pair 显示的 %d 字符 PIN", proto.PairInviteLen)))
	}
	m.reloadPair(p, f, f.focus) // the field shows the cleaned address
	m.popupVersion++
	f.gen, f.address, f.name = m.popupVersion, addr, name
	f.phase, f.check, f.failed, f.message = pairConnecting, "", false, ""
	p.hasEdit = false // lock terminal pastes as well as key edits
	ctx, cancel := context.WithTimeout(cmp.Or(m.ctx, context.Background()), pairWaitLimit)
	f.cancel = cancel
	f.events = make(chan pairEvent, 2)
	p.deadline = time.Now().Add(pairWaitLimit) // also keeps the countdown ticking
	m.pairing = f
	pair := m.pairDaemon
	if pair == nil {
		pair = client.PairDaemon
	}
	events, gen, invite, label := f.events, f.gen, f.pin, pairLabel()
	go func() {
		cred, err := pair(ctx, addr, invite, label, func(check string) {
			select {
			case events <- pairEvent{form: f, gen: gen, check: check}:
			default:
			}
		})
		events <- pairEvent{form: f, gen: gen, credential: cred, err: err, final: true}
	}()
	return m.waitPair(events)
}

// pairErrorText maps an attempt's error to a fixed message.
func (m *Model) pairErrorText(err error) string {
	switch {
	case errors.Is(err, client.ErrPairAddress):
		return m.tr("Use wss://, or ws:// only to this machine's loopback or a private IPv4 address (10/8, 172.16/12, 192.168/16)",
			"请使用 wss://（ws:// 仅限本机回环地址或私网 IPv4 地址：10/8、172.16/12、192.168/16）")
	case errors.Is(err, client.ErrPairInput):
		return m.tr("Invalid PIN or device name", "PIN 或设备名称无效")
	case errors.Is(err, client.ErrPairUnreachable):
		return m.tr("The daemon's pairing endpoint is unreachable", "无法连接 daemon 的配对入口")
	case errors.Is(err, client.ErrPairRejected):
		return m.tr("Not approved: wrong or expired PIN, or the host declined", "未获批准：PIN 错误或已过期，或主机拒绝")
	case errors.Is(err, client.ErrPairProtocol):
		return m.tr("Pairing protocol error", "配对协议错误")
	case errors.Is(err, client.ErrPairTimeout) || errors.Is(err, context.DeadlineExceeded):
		return m.tr("Pairing timed out: run mogud --pair on the host for a new PIN", "配对超时：请在主机运行 mogud --pair 获取新 PIN")
	}
	return m.tr("Pairing failed", "配对失败")
}

// pairDone handles an attempt's events. Results of an attempt that was
// cancelled, replaced or whose form is gone are dropped; a credential is
// saved only after a check code was shown and the host approved.
func (m *Model) pairDone(v pairEvent) tea.Cmd {
	f := v.form
	p := m.findPopup(pairTag)
	if f == nil || p == nil || p.stash != f || m.pairing != f || f.gen != v.gen || !f.busy() {
		return nil
	}
	if !v.final {
		if f.phase == pairConnecting && len(v.check) == 6 {
			f.phase, f.check = pairPending, v.check
		}
		return m.waitPair(f.events)
	}
	approved := f.phase == pairPending && v.err == nil && v.credential != ""
	f.stop()
	p.hasEdit = true
	m.pairing = nil
	p.deadline = time.Time{}
	if !approved {
		if errors.Is(v.err, context.Canceled) {
			return nil
		}
		f.failed, f.message = true, m.pairErrorText(v.err)
		if v.err == nil {
			f.message = m.tr("Pairing protocol error", "配对协议错误")
		}
		if errors.Is(v.err, client.ErrPairRejected) || errors.Is(v.err, client.ErrPairTimeout) || errors.Is(v.err, context.DeadlineExceeded) {
			f.setPIN(p, "") // single use: the host must issue a new one
		}
		return nil
	}
	if err := config.AddVerifiedDaemon(f.address, f.name, v.credential, true); err != nil {
		f.failed, f.message = true, m.tr("Paired, but the address or credential could not be saved: pair again", "已配对，但无法保存地址或凭据：请重新配对")
		f.setPIN(p, "")
		return nil
	}
	key := config.DaemonAliasKey(f.address, false)
	m.forgetWatch(key)
	m.pop(p)
	if aliases, err := config.DaemonAliases(); err == nil {
		m.daemonAliases = aliases
	}
	// Even if we are viewing a chat on this host, reconnect with the
	// replacement credential and fence any outstanding dial of the old one.
	if key == m.daemonKey() && m.workspace != nil {
		m.promoteChat()
	}
	return m.useDaemon(daemonItem{key: key, url: f.address})
}

// renderPairForm draws the form; geometry is box-relative.
func (m *Model) renderPairForm(p *popup, f *daemonPairForm, w, avail int) ([]string, popupGeom) {
	th := m.opts.Theme
	pw := min(60, max(1, w-4))
	inner := pw - 4
	const fieldX = 2 + len(formIndent) // border, frame padding, then form indent
	fieldW := inner - 2*len(formIndent)
	if fieldW < minPairFieldW || avail < 9 {
		f.rows, f.buttonRow = [pairFields]int{-1, -1, -1}, -1
		return m.compactPopup(p, w, avail, nil)
	}
	p.edit.Area.SetStyles(m.editorStyles())
	wrapped := func(body []string, text, color string) []string {
		for _, row := range wrapText(text, fieldW) {
			body = append(body, formIndent+paint(row, color))
		}
		return body
	}
	build := func(withDesc bool) []string {
		body := []string{formIndent + bold(clip(line(p.title), fieldW), th.Text)}
		if withDesc {
			body = wrapped(body, m.tr("Run mogud --pair on the daemon host, then enter its address and PIN, or paste the share link.",
				"在 daemon 主机运行 mogud --pair，然后填写地址和 PIN，或粘贴分享链接。"), th.Muted)
		}
		labels := [pairFields]string{
			m.tr("Address or invite link", "地址或邀请链接"),
			m.tr(fmt.Sprintf("PIN (%d chars)", proto.PairInviteLen), fmt.Sprintf("PIN（%d 字符）", proto.PairInviteLen)),
			m.tr("Name (optional)", "名称（可选）"),
		}
		values := f.values
		values[pairFieldPIN] = f.pin
		for i, label := range labels {
			value, color := line(values[i]), th.Muted
			if i == f.focus && !f.busy() {
				p.edit.Resize(fieldW, 1)
				value, _, _ = strings.Cut(p.edit.View(), "\n")
				color = th.Text
			}
			labelRow, valueRow := formFieldRows(label, value, fieldW, color)
			f.rows[i] = 2 + len(body)
			body = append(body, labelRow, valueRow)
		}
		body = append(body, paint(strings.Repeat("─", inner), th.Border))
		addr := f.address
		if !f.busy() {
			addr = strings.TrimSpace(f.value(p, pairFieldAddress))
		}
		if client.PlainPrivateAddress(addr) {
			body = wrapped(body, m.tr("ws:// on a private network: Mogu-encrypted, metadata visible; use only on a trusted network",
				"私网 ws://：Mogu 已加密但元数据可见，仅用于可信网络"), th.Warning)
		}
		switch f.phase {
		case pairConnecting:
			body = append(body, formIndent+paint(clip(m.tr("Connecting to the pairing endpoint…", "正在连接配对入口…"), fieldW), th.Muted))
		case pairPending:
			left := max(0, time.Until(p.deadline).Round(time.Second))
			code := f.check[:3] + " " + f.check[3:]
			body = append(body, formIndent+bold(clip(fmt.Sprintf(m.tr("Check code %s · %d:%02d left", "校验码 %s · 剩余 %d:%02d"), code, int(left/time.Minute), int(left%time.Minute/time.Second)), fieldW), th.Accent))
			body = wrapped(body, m.tr("Make sure the host shows the same code, then approve it there.", "请确认 daemon 主机显示相同的校验码，并在主机上批准。"), th.Muted)
		default:
			hint := m.tr("tab next · ", "tab 切换 · ") +
				m.pairActionKey("enter", "tui.select.confirm", "tui.input.submit") + m.tr(" pair and connect · ", " 配对并连接 · ") +
				m.pairActionKey("escape", "tui.select.cancel") + m.tr(" close", " 关闭")
			msg := cmp.Or(f.message, hint)
			body = wrapped(body, msg, render.Variant(f.failed, th.Warning, th.Muted))
		}
		submit, closeLabel := m.addFormLabels()
		if f.busy() {
			submit, closeLabel = "", m.tr("Cancel pairing", "取消配对")
		}
		f.buttonRow = 1 + len(body)
		f.submitX0, f.submitX1 = fieldX, fieldX+min(ansi.StringWidth(submit), fieldW)
		f.closeX0 = f.submitX1 + render.Variant(submit != "", 2, 0)
		f.closeX1 = min(f.closeX0+ansi.StringWidth(closeLabel), fieldX+fieldW)
		body = append(body, formActionRow(submit, closeLabel, fieldW, th))
		return body
	}
	body := build(true)
	if len(body)+2 > avail {
		body = build(false)
	}
	rows := m.boxFrame(body, pw, min(len(body)+2, avail), true)
	g := popupGeom{w: pw, h: len(rows), active: true}
	if !f.busy() && f.rows[f.focus] < g.h-1 {
		g.editable, g.editX, g.editY, g.editRows, g.editW = true, fieldX, f.rows[f.focus], 1, fieldW
	}
	return rows, g
}

// daemonPairClick handles a click at (x, y) in the coordinates of g. A click
// outside closes the form unless an attempt is running.
func (m *Model) daemonPairClick(p *popup, f *daemonPairForm, g popupGeom, x, y int) tea.Cmd {
	if !g.contains(x, y) {
		if f.busy() {
			return nil
		}
		return m.closePopup(p)
	}
	rx, ry := x-g.x, y-g.y
	if ry == f.buttonRow && ry < g.h-1 && rx < g.w-2 {
		switch {
		case rx >= f.submitX0 && rx < f.submitX1 && !f.busy():
			return m.submitPair(p, f)
		case rx >= f.closeX0 && rx < f.closeX1:
			return m.cancelPair(p, f)
		}
		return nil
	}
	if f.busy() || ry <= 0 || ry >= g.h-1 {
		return nil
	}
	for i := 0; i < pairFields; i++ {
		if f.rows[i] > 0 && (ry == f.rows[i] || ry == f.rows[i]-1) {
			m.focusPair(p, f, i)
			return nil
		}
	}
	return nil
}
