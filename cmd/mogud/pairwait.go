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
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	qrcode "github.com/skip2/go-qrcode"
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

const pairWaitUsage = `usage: mogud --pair [--state-dir DIR] [--public-url URL] [--web-url URL]

Opens a pairing window on the running mogud (it does not start a daemon),
prints a short-lived PIN, a share link and a QR code, and waits.
When a device asks to pair, compare the 6-digit check code shown on both
sides, then type the code to approve. Esc or Ctrl+C cancels the window;
the daemon keeps running.

  --public-url  the address devices reach mogud at: wss://HOST/ws, or ws://
                to a loopback or literal private IPv4 address (10/8,
                172.16/12, 192.168/16). Default: publicUrl in mogud.json,
                else the daemon's first private listen address, else its
                loopback address (this machine only).
  --web-url     the WebUI: https://, or http:// on a loopback or literal
                private IPv4 address (default: webUrl in mogud.json). The
                QR code then opens the WebUI with the address and PIN
                prefilled. The PIN stays in the link fragment, which
                browsers do not send to the server.

Mogu encrypts ws:// itself (the PIN, device credential and session), but
connection metadata stays visible and an http:// WebUI page can be altered
in transit. Use them only on a trusted private network; elsewhere use wss://
or an SSH tunnel.`

// pairStatusEvery is how often the waiter polls the window (tests shorten it).
var pairStatusEvery = 300 * time.Millisecond

var shareInvite = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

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
	public := flags.String("public-url", "", "address devices reach mogud at (wss://, or ws:// on loopback or private IPv4)")
	web := flags.String("web-url", "", "WebUI address (https://, or http:// on loopback or private IPv4)")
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
	dir, err := stateDir(*dirFlag)
	if err != nil {
		return err
	}
	// Everything shared is checked before any window opens.
	share, err := pairShareTargets(dir, *public, *web)
	if err != nil {
		return err
	}
	daemonURL, webURL := share.daemon, share.web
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
	if !shareInvite.MatchString(w.Invite) {
		return errors.New("invalid reply from mogud")
	}
	native := daemonURL + "#pin=" + w.Invite
	fmt.Fprintf(out, "PIN: %s\nExpires in: %s\nLink: %s\n", w.Invite, until(w.ExpiresAt), native)
	shared := native
	if webURL != "" {
		shared = webURL + "#daemon=" + url.QueryEscape(daemonURL) + "&pin=" + w.Invite
		fmt.Fprintf(out, "WebUI: %s\n", shared)
	}
	for _, u := range share.also {
		fmt.Fprintf(out, "Also reachable at: %s (same PIN)\n", u)
	}
	if share.daemonKind == sharePrivate || share.webKind == sharePrivate {
		fmt.Fprintln(out, plainShareNote)
	}
	if share.webKind == sharePrivate {
		fmt.Fprintln(out, "Scan with the phone's camera app (the in-page scanner needs HTTPS), or paste the link.")
	}
	if share.daemonKind == shareLoopback {
		fmt.Fprintln(out, "This address is loopback: only this machine can use it. For a phone or another computer, start mogud with --listen on a private address, or pass --public-url wss://… of a trusted proxy or tunnel.")
	}
	if err = writeQR(out, shared, isTerminal(out)); err != nil {
		return err
	}
	keys, restore := openKeys(in)
	defer restore()
	return waitPairing(ctx, keys, rawWriter(out, in), call, w, &approved)
}

// waitPairing polls the window and reads the host's keys until the device is
// approved, the host cancels, the window ends or the input closes.
func waitPairing(ctx context.Context, keys keySource, out io.Writer, call func(method, path string, body, result any) error, w proto.PairingOpened, approved *bool) error {
	fmt.Fprintln(out, "Waiting for a device… (Esc or Ctrl+C to cancel)")
	var typed []byte
	pending := proto.PairingStatus{}
	nextPoll := time.Time{}
	deadline := time.UnixMilli(w.ExpiresAt).Add(2 * time.Second)
	for {
		if ctx.Err() != nil {
			fmt.Fprintln(out, "\nPairing cancelled.")
			return nil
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
				fmt.Fprintf(out, "\nDevice: %s\nCheck code: %s\nCompare it with the code on the device, then type it to approve: ", oneLine(s.Label), s.Check)
			case s.State != proto.PairPending && pending.State == proto.PairPending:
				pending, typed = proto.PairingStatus{}, typed[:0]
				fmt.Fprintln(out, "\nThe device left. Waiting for a device…")
			}
			if w.ExpiresAt > 0 && now.After(deadline) {
				return errors.New("the pairing window expired")
			}
		}
		b, err := keys.wait(50 * time.Millisecond)
		if err != nil {
			fmt.Fprintln(out, "\nInput closed; pairing cancelled.")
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
				fmt.Fprintln(out, "\nPairing cancelled.")
				return nil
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
				if err := call(http.MethodPost, proto.PairingApprovePath, proto.PairingApprove{Check: code, WindowID: w.WindowID}, nil); err != nil {
					return err
				}
				*approved = true
				fmt.Fprintln(out, "\nDevice approved.")
				return nil
			case k >= '0' && k <= '9':
				if pending.State == proto.PairPending && len(typed) < 6 {
					typed = append(typed, k)
					fmt.Fprintf(out, "%c", k)
				}
			}
		}
	}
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
const plainShareNote = "ws:// / http:// on a private network: Mogu encrypts the connection, but metadata stays visible and an http:// " +
	"WebUI page can be altered in transit. Use it only on a trusted private network; elsewhere use wss:// or an SSH tunnel."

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
	daemon, web         string
	daemonKind, webKind shareKind
	also                []string // other private listen addresses of the daemon
}

// pairShareTargets resolves and checks the shared addresses: flags, then
// mogud.json, then the running daemon's listen addresses (first private,
// else loopback). Nothing is opened.
func pairShareTargets(dir, public, web string) (shareTargets, error) {
	var t shareTargets
	conf, err := daemon.LoadConfig(dir)
	if err != nil {
		return t, err
	}
	confPath := filepath.Join(dir, proto.DaemonConfigFile)
	var listening []string
	if e, err := endpoint.Read(dir); err == nil {
		listening = endpoint.URLs(e)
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
	case public != "" || conf.PublicURL != "":
		t.daemon, t.daemonKind, err = shareDaemonURL(cmp.Or(public, conf.PublicURL))
		if err != nil && public == "" {
			return t, fmt.Errorf("%s: publicUrl: %w", confPath, err)
		}
	case len(private) > 0:
		t.daemon, t.daemonKind = private[0], sharePrivate
	case loopback != "":
		t.daemon, t.daemonKind = loopback, shareLoopback
	default:
		return t, errors.New("cannot reach mogud on its private socket; is it running with this --state-dir?")
	}
	if err == nil && (web != "" || conf.WebURL != "") {
		t.web, t.webKind, err = shareWebURL(cmp.Or(web, conf.WebURL))
		if err != nil && web == "" {
			return t, fmt.Errorf("%s: webUrl: %w", confPath, err)
		}
	}
	if err != nil {
		return t, err
	}
	if t.web != "" && t.webKind == shareTLS && t.daemonKind == sharePrivate {
		return t, errors.New("an https:// WebUI cannot open a plain ws:// daemon on another host (browsers block mixed content): use an http:// WebUI on the private network, or a wss:// daemon address")
	}
	for _, u := range private {
		if u != t.daemon {
			t.also = append(t.also, u)
		}
	}
	return t, nil
}

// shareDaemonURL validates the address put in the share link: wss://, or
// ws:// to a loopback or literal private IPv4 address; no credentials, query
// or fragment. An empty or root path becomes the WebSocket path.
func shareDaemonURL(raw string) (string, shareKind, error) {
	bad := errors.New("--public-url must be wss://HOST[:PORT]/PATH, or ws:// to a loopback or private IPv4 address (10/8, 172.16/12, 192.168/16), without credentials, query or fragment")
	return shareURL(raw, "ws", proto.WSPath, bad)
}

// TLS may be used with any valid host. On plain connections, restrict
// both the daemon and the Web UI to loopback or private IPv4 literals.
func shareURL(raw, scheme, root string, bad error) (string, shareKind, error) {
	u, ok := endpoint.ParseAddress(raw)
	if !ok {
		return "", 0, bad
	}
	kind := shareTLS
	switch u.Scheme {
	case scheme + "s":
	case scheme:
		var ok bool
		if kind, ok = plainKind(u.Hostname()); !ok {
			return "", 0, bad
		}
	default:
		return "", 0, bad
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = root
	}
	return u.String(), kind, nil
}

// shareWebURL validates the WebUI address: https://, or http:// on a
// loopback or literal private IPv4 address.
func shareWebURL(raw string) (string, shareKind, error) {
	bad := errors.New("--web-url must be https://HOST[:PORT]/PATH, or http:// on a loopback or private IPv4 address, without credentials, query or fragment")
	return shareURL(raw, "http", "/", bad)
}

func isLoopbackHost(h string) bool {
	return strings.EqualFold(h, "localhost") || net.ParseIP(h).IsLoopback()
}

// writeQR draws content as a QR code with its 4-module quiet zone, two
// modules per character cell. On a terminal the colors are explicit (dark
// on light) so dark themes do not invert it; elsewhere full blocks mark
// dark modules.
func writeQR(out io.Writer, content string, color bool) error {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return err
	}
	bits := q.Bitmap()
	var b strings.Builder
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
	_, err = io.WriteString(out, b.String())
	return err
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

// rawWriter adds the carriage return a raw-mode terminal no longer inserts.
func rawWriter(out io.Writer, in *os.File) io.Writer {
	if in != nil && term.IsTerminal(in.Fd()) && isTerminal(out) {
		return crlf{out}
	}
	return out
}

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
