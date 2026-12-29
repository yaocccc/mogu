package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/term"
	qrcode "github.com/skip2/go-qrcode"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

const pairWaitUsage = `usage: mogud --pair [--state-dir DIR] [--url URL]

Opens a pairing window on the running mogud (it does not start a daemon),
prints a short-lived PIN, a share link and a QR code, and waits. Direct
listeners with the built-in WebUI share its page; otherwise the link uses
the WebSocket address unless you override it with --url.
Compare the 6-digit check code on both devices. In a terminal, press y to
approve only if they match, or n to reject. Esc or Ctrl+C cancels pairing;
the daemon keeps running. With redirected input or output, enter the code
and a newline to approve.

  --url         temporary override for the share link and QR code (not saved).
                Accepts an HTTP(S) root URL (https://HOST[:PORT]/, or http://
                on loopback or literal private IPv4) to share a direct #pin=
                WebUI link and derive its same-origin ws(s)://HOST[:PORT]/ws
                native link, or a native ws(s):// URL (wss://, or ws:// on
                loopback or literal private IPv4: 10/8, 172.16/12, 192.168/16;
                reverse-proxy paths allowed). Default: the daemon's first
                private listen address, else its loopback address (this
                machine only). The PIN stays in the link fragment, which
                browsers do not send to the server.

Mogu encrypts ws:// itself (the PIN, device credential and session), but
connection metadata stays visible and an http:// WebUI page can be altered
in transit. Use them only on a trusted private network; elsewhere use wss://
or an SSH tunnel.`

// pairStatusEvery is how often the waiter polls the window (tests shorten it).
var pairStatusEvery = 300 * time.Millisecond

// pairArg reports whether a top-level argument selects the waiting pairing
// mode ("mogud --pair").
func pairArg(a string) bool {
	name, value, explicit := strings.Cut(a, "=")
	if name != "-pair" && name != "--pair" {
		return false
	}
	if !explicit {
		return true
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

// keySource delivers terminal input without a background reader: wait
// returns the bytes available within d (none on timeout) or io.EOF.
type keySource interface {
	wait(d time.Duration) ([]byte, error)
}

// runPairWait implements "mogud --pair": it talks only to the private socket
// of an already running daemon. It never prints the private token or a
// device credential; the control API does not return them.
func runPairWait(ctx context.Context, args []string, in *os.File, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("mogud --pair", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dirFlag := flags.String("state-dir", "", "private mogu daemon state directory")
	rawURL := flags.String("url", "", "temporary share URL for the link and QR code (not saved)")
	flags.Usage = func() { fmt.Fprintln(stderr, pairWaitUsage) }
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return errors.New("mogud --pair: unexpected arguments")
	}
	urlSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "url" {
			urlSet = true
		}
	})
	dir, err := stateDir(*dirFlag)
	if err != nil {
		return err
	}
	// Everything shared is checked before any window opens.
	share, err := pairShareTargets(dir, *rawURL, urlSet)
	if err != nil {
		return err
	}
	c := pairClient(filepath.Join(dir, proto.LocalSocketFile))
	call := func(method, path string, body, result any) error {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return c.do(cctx, method, path, body, result)
	}
	var w proto.PairingOpened
	if err = call(http.MethodPost, proto.PairingOpenPath, nil, &w); err != nil {
		return err
	}
	// From here on the window is ours: close it on every way out but approval.
	approved := false
	defer func() {
		if !approved {
			cancelWindow(call, w)
		}
	}()
	if !proto.ValidPairInvite(w.Invite) {
		return errors.New("invalid reply from mogud")
	}
	nativeLink := share.daemon + "#pin=" + w.Invite
	shareLink := nativeLink
	if share.web != "" {
		shareLink = share.web + "#pin=" + w.Invite
	}
	// A long proxy path may exceed QR capacity. Don't publish an invite
	// that we are about to cancel.
	tty := isTerminal(out)
	var qr strings.Builder
	if err := writeQR(&qr, shareLink, tty); err != nil {
		return fmt.Errorf("cannot generate pairing QR code: %w", err)
	}
	interactive := tty && in != nil && term.IsTerminal(in.Fd())
	if interactive {
		fmt.Fprintf(out, "\x1b[1mPIN: %s\x1b[0m\nExpires in: %s\n", w.Invite, until(w.ExpiresAt))
		fmt.Fprintf(out, "Link: %s\n", shareLink)
	} else {
		fmt.Fprintf(out, "PIN: %s\nExpires in: %s\n", w.Invite, until(w.ExpiresAt))
		// Scripts expect the native WebSocket link, even with a bundled WebUI.
		fmt.Fprintf(out, "Link: %s\n", nativeLink)
		if shareLink != nativeLink {
			fmt.Fprintf(out, "WebUI: %s\n", shareLink)
		}
		for _, u := range share.also {
			fmt.Fprintf(out, "Also reachable at: %s (same PIN)\n", u)
		}
	}
	if share.kind == sharePrivate {
		fmt.Fprintln(out, plainShareNote)
	}
	if share.web != "" && share.kind == sharePrivate {
		fmt.Fprintln(out, "Scan with your camera app or open the link.")
	}
	if share.kind == shareLoopback {
		fmt.Fprintln(out, "A loopback address works only on this machine. Other devices need a LAN address or tunnel.")
	}
	if _, err := io.WriteString(out, qr.String()); err != nil {
		return err
	}
	keys, restore := openKeys(in)
	defer restore()
	err = waitPairing(ctx, keys, out, interactive, call, w, &approved)
	if interactive && err != nil {
		fmt.Fprint(out, "\r\n") // Keep errors off the active prompt.
	}
	return err
}

// waitPairing polls the window and reads the host's keys until the device is
// approved, the host cancels, the window ends or the input closes.
func waitPairing(ctx context.Context, keys keySource, out io.Writer, interactive bool, call func(method, path string, body, result any) error, w proto.PairingOpened, approved *bool) error {
	line := "\n"
	if interactive {
		out = crlf{out}
		line = "\r\x1b[2K" // Replace the current stage, leaving the link and QR intact.
		fmt.Fprint(out, "Waiting for a device…  Esc to cancel")
	} else {
		fmt.Fprintln(out, "Waiting for a device… (Esc or Ctrl+C to cancel)")
	}
	cancelled := func() error {
		fmt.Fprintln(out, line+"Pairing cancelled.")
		return nil
	}
	approve := func(check string) error {
		if err := call(http.MethodPost, proto.PairingApprovePath, proto.PairingApprove{Check: check, WindowID: w.WindowID}, nil); err != nil {
			return err
		}
		*approved = true
		fmt.Fprintln(out, line+"Device approved.")
		return nil
	}
	var typed []byte
	pending := proto.PairingStatus{}
	nextPoll := time.Time{}
	deadline := time.UnixMilli(w.ExpiresAt).Add(2 * time.Second)
	for {
		if ctx.Err() != nil {
			return cancelled()
		}
		if now := time.Now(); !now.Before(nextPoll) {
			nextPoll = now.Add(pairStatusEvery)
			var s proto.PairingStatus
			if err := call(http.MethodGet, proto.PairingStatusPath, nil, &s); err != nil {
				return err
			}
			switch {
			case !sameWindow(s, w):
				if w.ExpiresAt > 0 && now.After(time.UnixMilli(w.ExpiresAt)) {
					return errors.New("the pairing window expired")
				}
				return errors.New("the pairing window was closed")
			case s.State == proto.PairPending && (s.Check != pending.Check || s.Label != pending.Label || pending.State != proto.PairPending):
				if !checkCode.MatchString(s.Check) {
					return errors.New("invalid reply from mogud")
				}
				pending, typed = s, typed[:0]
				prompt := "Compare it with the code on the device, then type it to approve: "
				if interactive {
					if !discardPairTypeahead(ctx, keys) {
						return cancelled()
					}
					prompt = "Compare codes on both devices. Only approve if they match.\ny approve   n reject   Esc cancel"
				}
				fmt.Fprintf(out, "%sDevice: %s\nCheck code: %s\n%s", line, oneLine(s.Label), s.Check, prompt)
			case s.State != proto.PairPending && pending.State == proto.PairPending:
				pending, typed = proto.PairingStatus{}, typed[:0]
				fmt.Fprintln(out, line+"The device left. Waiting for a device…")
			}
			if w.ExpiresAt > 0 && now.After(deadline) {
				return errors.New("the pairing window expired")
			}
		}
		b, err := keys.wait(50 * time.Millisecond)
		if err != nil {
			fmt.Fprintln(out, line+"Input closed; pairing cancelled.")
			return nil
		}
		for i := 0; i < len(b); i++ {
			switch k := b[i]; {
			case k == 0x1b && i+1 < len(b) && (b[i+1] == '[' || b[i+1] == 'O'):
				// An escape sequence (arrow keys…): skip it.
				i += 2
				for i < len(b) && !(b[i] >= 0x40 && b[i] <= 0x7e) {
					i++
				}
			case k == 0x03 || k == 0x1b: // Ctrl+C or a bare Esc
				return cancelled()
			case interactive:
				if pending.State != proto.PairPending || len(b) != 1 || ctx.Err() != nil {
					continue
				}
				switch k {
				case 'y', 'Y':
					return approve(pending.Check)
				case 'n', 'N':
					fmt.Fprintln(out, line+"Device rejected.")
					return nil
				}
			case k == 0x7f || k == 0x08:
				if len(typed) > 0 {
					typed = typed[:len(typed)-1]
					fmt.Fprint(out, "\b \b")
				}
			case k == '\r' || k == '\n':
				if pending.State != proto.PairPending || len(typed) == 0 {
					continue
				}
				code := string(typed)
				typed = typed[:0]
				if code != pending.Check {
					fmt.Fprint(out, "\nThat is not the check code. Type the code shown on the device: ")
					continue
				}
				return approve(code)
			case k >= '0' && k <= '9':
				if pending.State == proto.PairPending && len(typed) < 6 {
					typed = append(typed, k)
					fmt.Fprintf(out, "%c", k)
				}
			}
		}
	}
}

// Discard keys queued before the prompt, including while polling for a device.
// An interrupt or closed terminal still cancels the window.
func discardPairTypeahead(ctx context.Context, keys keySource) bool {
	for ctx.Err() == nil {
		b, err := keys.wait(0)
		if err != nil || string(b) == "\x1b" || strings.ContainsRune(string(b), '\x03') {
			return false
		}
		if len(b) == 0 {
			return true
		}
	}
	return false
}

// sameWindow reports whether a status reply describes the window this
// waiter opened. Daemons that send a window ID are matched on it; older ones
// on the expiry, which a reopened window always changes.
func sameWindow(s proto.PairingStatus, w proto.PairingOpened) bool {
	if s.State != proto.PairOpen && s.State != proto.PairPending {
		return false
	}
	if w.WindowID != "" {
		return s.WindowID == w.WindowID
	}
	return s.ExpiresAt == w.ExpiresAt
}

// cancelWindow closes the window if it is still this waiter's, within a short
// timeout even when the caller was interrupted. The daemon keeps running.
func cancelWindow(call func(method, path string, body, result any) error, w proto.PairingOpened) {
	var s proto.PairingStatus
	if call(http.MethodGet, proto.PairingStatusPath, nil, &s) != nil || !sameWindow(s, w) {
		return
	}
	_ = call(http.MethodPost, proto.PairingCancelPath, proto.PairingCancel{WindowID: w.WindowID}, nil)
}

// plainShareNote is printed when a shared address is plain ws:// or http://
// on a private network address.
const plainShareNote = "Use only on a trusted private network. Mogu encrypts traffic, but metadata is visible and HTTP pages can be altered."

// shareKind is how a shared address is reached.
type shareKind int

const (
	shareTLS      shareKind = iota // wss:// or https://
	shareLoopback                  // plain, this machine only
	sharePrivate                   // plain, on a literal private IPv4 address
)

// plainKind classifies the host of a plain ws:// or http:// address; ok is
// false for any other host (public addresses, other names).
func plainKind(host string) (shareKind, bool) {
	if isLoopbackHost(host) {
		return shareLoopback, true
	}
	if endpoint.PrivateIPv4(host) {
		return sharePrivate, true
	}
	return 0, false
}

// shareTargets is what "mogud --pair" shares.
type shareTargets struct {
	daemon string // native ws(s):// address without fragment
	web    string // same-origin http(s):// root URL for direct #pin= short link, if any
	kind   shareKind
	also   []string // other private listen addresses of the daemon
}

// pairShareTargets resolves and checks the shared addresses: an explicit
// --url override (temporary, never saved), else the running daemon's listen
// addresses (first private, else loopback). Nothing is opened.
func pairShareTargets(dir, rawURL string, hasURL bool) (shareTargets, error) {
	var t shareTargets
	var listening []string
	var embedded bool
	if e, err := endpoint.Read(dir); err == nil {
		listening = endpoint.URLs(e)
		embedded = e.Web
	}
	var private []string
	var loopback string
	for _, raw := range listening {
		if u, kind, err := shareDaemonURL(raw); err == nil && kind == sharePrivate {
			private = append(private, u)
		} else if err == nil && kind == shareLoopback {
			loopback = cmp.Or(loopback, u)
		}
	}
	switch {
	case hasURL:
		var err error
		t.daemon, t.web, t.kind, err = parsePairURL(rawURL)
		if err != nil {
			return t, err
		}
	case len(private) > 0:
		t.daemon, t.kind = private[0], sharePrivate
	case loopback != "":
		t.daemon, t.kind = loopback, shareLoopback
	default:
		return t, errors.New("cannot reach mogud on its private socket; is it running with this --state-dir?")
	}
	// Built-in WebUI shares its same-origin root when using a direct listener.
	if embedded && !hasURL {
		u, _ := url.Parse(t.daemon) // validated by shareDaemonURL
		t.web = "http://" + u.Host + "/"
	}
	for _, u := range private {
		if u != t.daemon {
			t.also = append(t.also, u)
		}
	}
	return t, nil
}

var errBadPairURL = errors.New("--url must be https://HOST[:PORT]/ or wss://HOST[:PORT][/PATH], or http://HOST[:PORT]/ or ws://HOST[:PORT][/PATH] to a loopback or private IPv4 address (10/8, 172.16/12, 192.168/16), without credentials, query or fragment")

// parsePairURL validates a --url override. An HTTP(S) root URL generates a
// direct #pin= WebUI link and derives its same-origin ws(s)://HOST/ws native
// address. A ws(s):// URL (empty or "/" path becomes "/ws"; reverse-proxy
// paths are preserved) is shared as a native link only. Plain http:// and
// ws:// are restricted to loopback or literal private IPv4 addresses.
func parsePairURL(raw string) (daemon, web string, kind shareKind, err error) {
	u, ok := endpoint.ParseAddress(raw)
	if !ok || strings.ContainsFunc(u.Path, unicode.IsControl) {
		return "", "", 0, errBadPairURL
	}
	switch u.Scheme {
	case "https", "http":
		if u.Path != "" && u.Path != "/" {
			return "", "", 0, errBadPairURL
		}
		if u.Scheme == "https" {
			return "wss://" + u.Host + proto.WSPath, "https://" + u.Host + "/", shareTLS, nil
		}
		kind, ok = plainKind(u.Hostname())
		if !ok {
			return "", "", 0, errBadPairURL
		}
		return "ws://" + u.Host + proto.WSPath, "http://" + u.Host + "/", kind, nil
	case "wss", "ws":
		kind = shareTLS
		if u.Scheme == "ws" {
			kind, ok = plainKind(u.Hostname())
			if !ok {
				return "", "", 0, errBadPairURL
			}
		}
		if u.Path == "" || u.Path == "/" {
			u.Path = proto.WSPath
		}
		return u.String(), "", kind, nil
	default:
		return "", "", 0, errBadPairURL
	}
}

// shareDaemonURL validates a daemon listener ws(s):// address.
func shareDaemonURL(raw string) (string, shareKind, error) {
	daemon, web, kind, err := parsePairURL(raw)
	if err != nil || web != "" {
		return "", 0, errBadPairURL
	}
	return daemon, kind, nil
}

func isLoopbackHost(h string) bool {
	return strings.EqualFold(h, "localhost") || net.ParseIP(h).IsLoopback()
}

// writeQR draws content as a QR code with its 4-module quiet zone, two
// modules per character cell. On a terminal the colors are explicit (dark
// on light) so dark themes do not invert it; elsewhere full blocks mark
// dark modules.
func writeQR(b *strings.Builder, content string, color bool) error {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return err
	}
	bits := q.Bitmap()
	for y := 0; y < len(bits); y += 2 {
		if color {
			b.WriteString("\x1b[38;2;0;0;0;48;2;255;255;255m")
		}
		for x := range bits[y] {
			top, bottom := bits[y][x], y+1 < len(bits) && bits[y+1][x]
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		if color {
			b.WriteString("\x1b[0m")
		}
		b.WriteString("\n")
	}
	return nil
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// openKeys puts a terminal into raw mode so Esc and Ctrl+C arrive at once;
// restore returns it to its previous mode. Pipes are read as they are.
func openKeys(in *os.File) (keySource, func()) {
	if in == nil {
		return noKeys{}, func() {}
	}
	restore := func() {}
	if term.IsTerminal(in.Fd()) {
		if st, err := term.MakeRaw(in.Fd()); err == nil {
			restore = func() { _ = term.Restore(in.Fd(), st) }
		}
	}
	return fileKeys(in), restore
}

// crlf adds the carriage return a raw-mode terminal no longer inserts.
type crlf struct{ w io.Writer }

func (c crlf) Write(p []byte) (int, error) {
	if _, err := c.w.Write([]byte(strings.ReplaceAll(string(p), "\n", "\r\n"))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// noKeys is input that never delivers a key; only signals and the window
// end the wait.
type noKeys struct{}

func (noKeys) wait(d time.Duration) ([]byte, error) {
	time.Sleep(d)
	return nil, nil
}
