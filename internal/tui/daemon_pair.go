package tui

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/input"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
)

// The "+ Add daemon" form pairs this client with a remote daemon the way the
// host offers it: the host runs `mogud --pair`, which shows a short-lived
// seven-digit PIN (and a share link). The form takes the address (or the
// pasted link), the PIN, an optional name and whether to remember the device
// credential on this machine. Submitting opens a separate, short pairing
// connection (client.PairDaemon); the daemon answers with a six-digit check
// code that both sides show, and only after the host approves that code does
// the same connection carry the device credential. The current connection
// and session are never touched, no master token is read or sent, and the
// form never shows, logs or toasts the PIN or the credential: its messages
// are fixed texts. Links are split here, locally: query and fragment never
// leave this process.

const pairTag = "daemon-pair"

// pairFunc is client.PairDaemon (replaced in tests).
type pairFunc func(ctx context.Context, address, invite, label string, onPending func(check string)) (string, error)

const (
	pairFieldAddress = iota
	pairFieldPIN
	pairFieldName
	pairFieldRemember
	pairFields
)

const (
	pairIdle       = iota
	pairConnecting // the pairing connection is being set up
	pairPending    // the check code is shown; waiting for the host
)

const (
	pairPINDigits = 7
	// pairWaitLimit bounds one attempt on this side; the host's PIN window
	// is at most as long, so the countdown never promises more time.
	pairWaitLimit = 2 * time.Minute
)

type daemonPairForm struct {
	values   [pairFields]string // address and name while their field is not focused
	pin      string             // digits only, never drawn
	remember bool
	focus    int
	message  string // a fixed text: never the input
	failed   bool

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

func (m *Model) pairCall() pairFunc {
	if m.pairDaemon != nil {
		return m.pairDaemon
	}
	return client.PairDaemon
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
	// Pasted text arrives in p.edit (keys.go) and is sorted out here.
	p.change = func(m *Model, p *popup) tea.Cmd { m.pairPasted(p, f); return nil }
	p.cancel = func(m *Model) tea.Cmd { f.stop(); m.openDaemonMenuAt(1 << 30); return nil }
	m.push(p)
	focus := pairFieldAddress
	if address != "" {
		focus = pairFieldPIN
	}
	f.focus = -1
	m.focusPair(p, f, focus)
}

// focusPair moves the focus. The focused text field is edited in p.edit, so
// the popup's cursor and paste handling apply to it; the PIN and the toggle
// leave p.edit as an empty scratch editor.
func (m *Model) focusPair(p *popup, f *daemonPairForm, i int) {
	if f.focus == pairFieldAddress || f.focus == pairFieldName {
		f.values[f.focus] = p.edit.Value()
	}
	f.focus = (i + pairFields) % pairFields
	p.edit = input.New()
	switch f.focus {
	case pairFieldAddress:
		p.edit.Area.Placeholder = "wss://host/ws"
		p.edit.SetValue(f.values[f.focus])
	case pairFieldName:
		p.edit.Area.Placeholder = m.tr("e.g. build box", "例如 构建机")
		p.edit.SetValue(f.values[f.focus])
	}
	p.edit.Area.Focus()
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
// and a WebUI link https://…/#daemon=<ws address>&pin=<digits>. It returns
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
	params := func(raw string) (url.Values, bool) {
		if raw == "" {
			return url.Values{}, true
		}
		v, err := url.ParseQuery(raw)
		return v, err == nil
	}
	query, ok1 := params(u.RawQuery)
	frag, ok2 := params(u.EscapedFragment())
	if !ok1 || !ok2 {
		return "", "", false
	}
	switch scheme {
	case "ws", "wss":
		for k := range query {
			if k != "pin" {
				return "", "", false
			}
		}
		for k := range frag {
			if k != "pin" {
				return "", "", false
			}
		}
		pins := append(query["pin"], frag["pin"]...)
		if len(pins) > 1 || (len(pins) == 1 && !validPIN(pins[0])) || u.ForceQuery {
			return "", "", false
		}
		if len(pins) == 1 {
			pin = pins[0]
		}
		if u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery && !strings.HasSuffix(s, "#") {
			return s, pin, true
		}
		bare := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}
		return bare.String(), pin, true
	case "http", "https":
		if u.RawQuery != "" || u.ForceQuery || len(frag) != 2 || len(frag["daemon"]) != 1 || len(frag["pin"]) != 1 {
			return "", "", false
		}
		inner := frag["daemon"][0]
		if strings.ContainsAny(inner, "?#") {
			return "", "", false
		}
		d, err := url.Parse(inner)
		if err != nil || (strings.ToLower(d.Scheme) != "ws" && strings.ToLower(d.Scheme) != "wss") || !validPIN(frag["pin"][0]) {
			return "", "", false
		}
		return inner, frag["pin"][0], true
	}
	if strings.ContainsAny(s, "?#") {
		return "", "", false
	}
	return s, "", true
}

func validPIN(s string) bool {
	if len(s) != pairPINDigits {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// looksLikeLink reports text that should be split before it stays in the
// address field (a pasted share link).
func looksLikeLink(s string) bool {
	return strings.ContainsAny(s, "?#") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), "http")
}

// pairPasted sorts pasted text into the fields. A pasted share link fills
// the address and the PIN; an unrecognised link is cleared rather than kept
// on screen, since it may carry a PIN.
func (m *Model) pairPasted(p *popup, f *daemonPairForm) {
	text := p.edit.Value()
	switch f.focus {
	case pairFieldAddress:
		f.failed, f.message = false, ""
		if looksLikeLink(text) {
			m.pairTakeLink(p, f, text)
		}
		if looksLikeLink(p.edit.Value()) {
			p.edit.SetValue("")
			f.failed, f.message = true, m.tr("Unrecognised invite link: cleared", "无法识别的邀请链接，已清空")
		}
	case pairFieldName:
	default:
		p.edit.SetValue("")
		if strings.Contains(text, "://") {
			m.pairTakeLink(p, f, text)
			return
		}
		for _, r := range text {
			if r >= '0' && r <= '9' && f.focus == pairFieldPIN && len(f.pin) < pairPINDigits {
				f.pin += string(r)
			}
		}
	}
}

// pairTakeLink fills the address (and the PIN) from a recognised link.
func (m *Model) pairTakeLink(p *popup, f *daemonPairForm, text string) bool {
	addr, pin, ok := splitInvite(text)
	if !ok {
		return false
	}
	f.values[pairFieldAddress] = addr
	if f.focus == pairFieldAddress {
		p.edit.SetValue(addr)
	}
	if pin != "" {
		f.pin = pin
		f.failed, f.message = false, m.tr("PIN filled in from the invite link", "已从邀请链接填入 PIN")
	}
	return true
}

func (m *Model) daemonPairKey(p *popup, f *daemonPairForm, k tea.KeyPressMsg, ch string) tea.Cmd {
	match := func(a string) bool { return m.opts.Keys.Match(a, ch) }
	if match("tui.select.cancel") {
		if f.busy() {
			m.cancelPair(p, f)
			return nil
		}
		return m.closePopup(p)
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
	}
	switch f.focus {
	case pairFieldRemember:
		if ch == "space" {
			f.remember = !f.remember
		}
		return nil
	case pairFieldPIN:
		switch {
		case len(ch) == 1 && ch[0] >= '0' && ch[0] <= '9':
			if len(f.pin) < pairPINDigits {
				f.pin += ch
			}
		case ch == "backspace" && f.pin != "":
			f.pin = f.pin[:len(f.pin)-1]
		case ch == "ctrl+u":
			f.pin = ""
		}
		return nil
	}
	if match("tui.input.newLine") {
		return nil
	}
	before := p.edit.Value()
	var cmd tea.Cmd
	handled := false
	for _, a := range m.opts.Keys.Actions() {
		if strings.HasPrefix(a, "tui.editor.") && match(a) {
			cmd, handled = p.edit.Update(a, k), true
			break
		}
	}
	if !handled {
		cmd = p.edit.Update("", k)
	}
	if v := p.edit.Value(); v != before {
		f.failed, f.message = false, ""
		// A typed link is split once it is complete; partial text stays.
		if f.focus == pairFieldAddress && looksLikeLink(v) {
			m.pairTakeLink(p, f, v)
		}
	}
	return cmd
}

// cancelPair stops the running attempt and keeps the form for another try.
func (m *Model) cancelPair(p *popup, f *daemonPairForm) {
	f.stop()
	if m.pairing == f {
		m.pairing = nil
	}
	p.deadline = time.Time{}
	f.failed, f.message = false, m.tr("Pairing cancelled", "已取消配对")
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
	m.focusPair(p, f, f.focus) // keep the focused field's text
	raw := strings.TrimSpace(f.values[pairFieldAddress])
	addr, pin, ok := splitInvite(raw)
	if !ok {
		f.values[pairFieldAddress] = ""
		return m.pairProblem(p, f, pairFieldAddress, m.tr("Unrecognised invite link", "无法识别的邀请链接"))
	}
	if pin != "" {
		f.pin = pin
	}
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
	if !validPIN(f.pin) {
		return m.pairProblem(p, f, pairFieldPIN, m.tr("Enter the 7-digit PIN shown by mogud --pair", "请输入 mogud --pair 显示的 7 位 PIN"))
	}
	m.reloadPair(p, f, f.focus) // the field shows the cleaned address
	m.popupVersion++
	f.gen, f.address, f.name = m.popupVersion, addr, name
	f.phase, f.check, f.failed, f.message = pairConnecting, "", false, ""
	parent := m.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, pairWaitLimit)
	f.cancel = cancel
	f.events = make(chan pairEvent, 2)
	p.deadline = time.Now().Add(pairWaitLimit) // also keeps the countdown ticking
	m.pairing = f
	pair, events, gen, invite, label := m.pairCall(), f.events, f.gen, f.pin, pairLabel()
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
			f.pin = "" // single use: the host must issue a new one
		}
		return nil
	}
	if err := config.AddVerifiedDaemon(f.address, f.name, v.credential, f.remember); err != nil {
		f.failed, f.message = true, m.tr("Paired, but it could not be saved (tui.json): pair again", "已配对，但无法保存（tui.json）：请重新配对")
		f.pin = ""
		return nil
	}
	addr := f.address
	key := config.DaemonAliasKey(addr, false)
	if f.remember {
		delete(m.memCreds, key)
	} else if key != "" {
		// Kept in memory for this run only, so the daemon can be switched to.
		m.memCreds[key] = v.credential
	}
	m.pop(p)
	if key != "" && key == m.daemonKey() && m.conn == nil && m.link.authFailed && m.opts.Connect != nil {
		// Paired again with the current daemon, which had refused this
		// device: reconnect with the new credential (not a switch).
		m.notice(m.tr("Paired again; reconnecting", "已重新配对，正在重新连接"))
		return m.switchDaemon(key, false, addr, m.opts.Connect(DaemonTarget{URL: addr, Token: v.credential}), false)
	}
	what := m.tr("Daemon paired and saved; the current session is unchanged · choose it in this menu to switch", "已配对并保存 daemon；当前会话不受影响 · 在此菜单中选择即可切换")
	if !f.remember {
		what += m.tr(" (credential not remembered: usable until this client exits)", "（未记住设备凭据：仅本次运行可用，退出后需重新配对）")
	}
	m.notice(what)
	m.openDaemonMenuAt(0)
	if mp := m.findPopup("daemon"); mp != nil {
		if st, ok := mp.stash.(*daemonMenu); ok {
			for i, it := range st.items {
				if it.key == key {
					st.selected = i + 1
				}
			}
		}
	}
	return nil
}

// renderPairForm draws the form; geometry is box-relative.
func (m *Model) renderPairForm(p *popup, f *daemonPairForm, w, avail int) ([]string, popupGeom) {
	th := m.opts.Theme
	pw := min(60, max(1, w-4))
	inner := pw - 4
	if inner < 10 || avail < 6 {
		return m.compactPopup(p, w, avail, nil)
	}
	p.edit.Area.SetStyles(m.editorStyles())
	label := func(s string, i int) string {
		c := th.Muted
		if f.focus == i && !f.busy() {
			c = th.Text
		}
		return paint(ansi.Truncate(s, inner, "…"), c)
	}
	field := func(i int) string {
		c := th.Muted
		if f.focus == i && !f.busy() {
			c = th.Text
			p.edit.Resize(inner, 1)
			return "\x1b[4m" + fit(strings.Split(p.edit.View(), "\n")[0], inner) + "\x1b[24m"
		}
		v := line(f.values[i])
		if v == "" {
			v = map[int]string{pairFieldAddress: "wss://host/ws", pairFieldName: m.tr("optional", "可选")}[i]
			c = th.Dim
		}
		return "\x1b[4m" + paint(fit(v, inner), c) + "\x1b[24m"
	}
	desc := wrapText(m.tr("Run mogud --pair on the daemon host, then enter its address and PIN, or paste the share link.",
		"在 daemon 主机运行 mogud --pair，然后填写地址和 PIN，或粘贴分享链接。"), inner)
	build := func(withDesc bool) []string {
		body := []string{bold(clip(line(p.title), inner), th.Text)}
		if withDesc {
			for _, l := range desc {
				body = append(body, paint(l, th.Muted))
			}
		}
		body = append(body, label(m.tr("Address or invite link", "地址或邀请链接"), pairFieldAddress))
		f.rows[pairFieldAddress] = 1 + len(body)
		body = append(body, field(pairFieldAddress))
		count := fmt.Sprintf("%d/%d", len(f.pin), pairPINDigits)
		pinLabel := ansi.Truncate(m.tr("PIN (7 digits, hidden)", "PIN（7 位，不显示）"), max(1, inner-len(count)-1), "…")
		body = append(body, label(pinLabel, pairFieldPIN)+strings.Repeat(" ", max(1, inner-ansi.StringWidth(pinLabel)-len(count)))+paint(count, th.Muted))
		f.rows[pairFieldPIN] = 1 + len(body)
		pc := th.Muted
		if f.focus == pairFieldPIN && !f.busy() {
			pc = th.Accent
		}
		body = append(body, paint(strings.Repeat("•", len(f.pin)), pc)+paint(strings.Repeat("·", pairPINDigits-len(f.pin)), th.Dim))
		body = append(body, label(m.tr("Name (optional)", "名称（可选）"), pairFieldName))
		f.rows[pairFieldName] = 1 + len(body)
		body = append(body, field(pairFieldName))
		box := "[ ]"
		if f.remember {
			box = "[x]"
		}
		f.rows[pairFieldRemember] = 1 + len(body)
		body = append(body, label(box+" "+m.tr("Remember the device credential on this machine", "在本机记住设备凭据"), pairFieldRemember))
		body = append(body, paint(strings.Repeat("─", inner), th.Border))
		addr := f.address
		if !f.busy() {
			addr = strings.TrimSpace(f.value(p, pairFieldAddress))
		}
		if client.PlainPrivateAddress(addr) {
			for _, l := range wrapText(m.tr("Plain ws:// on a private network: not encrypted, use only on a trusted network",
				"私网明文 ws://：不加密，仅用于可信网络"), inner) {
				body = append(body, paint(l, th.Warning))
			}
		}
		switch f.phase {
		case pairConnecting:
			body = append(body, paint(clip(m.tr("Connecting to the pairing endpoint…", "正在连接配对入口…"), inner), th.Muted))
		case pairPending:
			left := max(0, time.Until(p.deadline).Round(time.Second))
			code := f.check[:3] + " " + f.check[3:]
			body = append(body, bold(clip(fmt.Sprintf(m.tr("Check code %s · %d:%02d left", "校验码 %s · 剩余 %d:%02d"), code, int(left/time.Minute), int(left%time.Minute/time.Second)), inner), th.Accent))
			for _, l := range wrapText(m.tr("Make sure the host shows the same code, then approve it there.", "请确认 daemon 主机显示相同的校验码，并在主机上批准。"), inner) {
				body = append(body, paint(l, th.Muted))
			}
		default:
			msg, c := f.message, th.Muted
			if f.failed {
				c = th.Warning
			}
			if msg == "" {
				msg = m.tr("Tab next · Space toggle · Enter pair · Esc close", "Tab 切换 · Space 勾选 · Enter 配对 · Esc 关闭")
			}
			for _, l := range wrapText(msg, inner) {
				body = append(body, paint(l, c))
			}
		}
		submit, closeLabel := "[ "+m.tr("Pair", "配对")+" ]", "[ "+m.tr("Cancel", "取消")+" ]"
		if f.busy() {
			submit, closeLabel = "", "[ "+m.tr("Cancel pairing", "取消配对")+" ]"
		}
		f.buttonRow = 1 + len(body)
		f.submitX0, f.submitX1 = 2, 2+ansi.StringWidth(submit)
		f.closeX0 = f.submitX1
		if submit != "" {
			f.closeX0 += 2
		}
		f.closeX1 = f.closeX0 + ansi.StringWidth(closeLabel)
		row := ""
		if submit != "" {
			row = paint(submit, th.Accent) + "  "
		}
		body = append(body, row+paint(closeLabel, th.Muted))
		return body
	}
	body := build(true)
	if len(body)+2 > avail {
		body = build(false)
	}
	height := min(avail, len(body)+2)
	rows := []string{paint("╭"+strings.Repeat("─", pw-2)+"╮", th.Accent)}
	for _, l := range fitRows(body, inner, height-2) {
		rows = append(rows, paint("│", th.Accent)+" "+l+" "+paint("│", th.Accent))
	}
	rows = append(rows, paint("╰"+strings.Repeat("─", pw-2)+"╯", th.Accent))
	rows = frames.Gradient("popup", rows, pw, th)
	g := popupGeom{w: pw, h: len(rows), active: true}
	if !f.busy() && (f.focus == pairFieldAddress || f.focus == pairFieldName) && f.rows[f.focus] < g.h-1 {
		g.editable, g.editX, g.editY, g.editRows, g.editW = true, 2, f.rows[f.focus], 1, inner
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
	if ry == f.buttonRow {
		switch {
		case rx >= f.submitX0 && rx < f.submitX1 && !f.busy():
			return m.submitPair(p, f)
		case rx >= f.closeX0 && rx < f.closeX1:
			if f.busy() {
				m.cancelPair(p, f)
				return nil
			}
			return m.closePopup(p)
		}
		return nil
	}
	if f.busy() {
		return nil
	}
	for i := 0; i < pairFields; i++ {
		if ry == f.rows[i] || (i != pairFieldRemember && ry == f.rows[i]-1) {
			if i == pairFieldRemember {
				f.remember = !f.remember
			}
			m.focusPair(p, f, i)
			return nil
		}
	}
	return nil
}
