package main

import (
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
	"unicode"

	"github.com/charmbracelet/x/term"
	qrcode "github.com/skip2/go-qrcode"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

const pairWaitUsage = `usage: mogud --pair [--state-dir DIR] [--public-url wss://HOST/ws] [--web-url https://WEBUI/]
       mogud --pair --allow-private-http --public-url ws://PRIVATE-IP:PORT/ws --web-url http://PRIVATE-IP:PORT/

Opens a pairing window on the running mogud (it does not start a daemon),
prints a short-lived PIN, a share link and a QR code, and waits.
When a device asks to pair, compare the 6-digit check code shown on both
sides, then type the code to approve. Esc or Ctrl+C cancels the window;
the daemon keeps running.

  --public-url  the address devices reach mogud at: wss://, or ws:// to a
                loopback address (default: the local loopback address,
                which works only on this machine)
  --web-url     a trusted WebUI (https://; http:// only on loopback); the
                QR code then opens the WebUI with the address and PIN
                prefilled. The PIN stays in the link fragment, which
                browsers do not send to the server.
  --allow-private-http
                share plain ws:// and http:// on one private IPv4 address
                (10/8, 172.16/12, 192.168/16) with the same port for both.
                Mogu does not encrypt this traffic: use it only inside an
                encrypted private network (e.g. EasyTier) where the daemon
                is not exposed to the internet. The WebUI must be built
                with VITE_MOGU_PRIVATE_HTTP_ORIGIN=http://PRIVATE-IP:PORT.`

// pairStatusEvery is how often the waiter polls the window (tests shorten it).
var pairStatusEvery = 300 * time.Millisecond

var shareInvite = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// pairArg reports whether a top-level argument selects the waiting pairing
// mode ("mogud --pair").
func pairArg(a string) bool {
	switch a {
	case "--pair", "-pair", "--pair=true", "-pair=true":
		return true
	}
	return false
}

// windowOpened and windowStatus extend the control API replies with the
// window identity when the daemon sends it (unknown to older daemons).
type windowOpened struct {
	proto.PairingOpened
	WindowID string `json:"windowId,omitempty"`
}

type windowStatus struct {
	proto.PairingStatus
	WindowID string `json:"windowId,omitempty"`
}

type windowBody struct {
	Check    string `json:"check,omitempty"`
	WindowID string `json:"windowId,omitempty"`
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
	dir := flags.String("state-dir", "", "private mogu daemon state directory")
	public := flags.String("public-url", "", "address devices reach mogud at (wss://, or ws:// on loopback)")
	web := flags.String("web-url", "", "trusted WebUI address (https://)")
	privateHTTP := flags.Bool("allow-private-http", false, "share plain ws:// and http:// on one private IPv4 address (encrypted private networks only)")
	flags.Usage = func() { fmt.Fprintln(stderr, pairWaitUsage) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return errors.New("mogud --pair: unexpected arguments")
	}
	if *dir == "" {
		var err error
		if *dir, err = endpoint.StateDir(); err != nil {
			return err
		}
	}
	local := ""
	if e, err := endpoint.Read(*dir); err == nil {
		local = e.URL
	}
	daemonURL := *public
	if daemonURL == "" && !*privateHTTP {
		daemonURL = local
	}
	if daemonURL == "" && !*privateHTTP {
		return errors.New("cannot reach mogud on its private socket; is it running with this --state-dir?")
	}
	var (
		loopback bool
		webURL   string
		err      error
	)
	if *privateHTTP {
		// Checked before any window opens.
		if daemonURL, webURL, err = sharePrivateHTTP(daemonURL, *web); err != nil {
			return err
		}
	} else {
		if daemonURL, loopback, err = shareDaemonURL(daemonURL); err != nil {
			return err
		}
		if *web != "" {
			if webURL, err = shareWebURL(*web); err != nil {
				return err
			}
		}
	}
	c := pairClient(filepath.Join(*dir, proto.LocalSocketFile))
	call := func(method, path string, body, result any) error {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return c.do(cctx, method, path, body, result)
	}
	var w windowOpened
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
	if *privateHTTP {
		fmt.Fprintln(out, "Plain HTTP on a private address: Mogu does not encrypt it. Use it only inside an encrypted private network (e.g. EasyTier); never expose the daemon to the internet.")
		fmt.Fprintln(out, "Scan with the phone's camera app (the in-page scanner needs HTTPS), or paste the link.")
	}
	if loopback {
		fmt.Fprintln(out, "This address is loopback: only this machine can use it. For a phone or another computer, pass --public-url wss://… of a trusted proxy or tunnel.")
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
func waitPairing(ctx context.Context, keys keySource, out io.Writer, call func(method, path string, body, result any) error, w windowOpened, approved *bool) error {
	fmt.Fprintln(out, "Waiting for a device… (Esc or Ctrl+C to cancel)")
	var typed []byte
	pending := windowStatus{}
	nextPoll := time.Time{}
	deadline := time.UnixMilli(w.ExpiresAt).Add(2 * time.Second)
	for {
		if ctx.Err() != nil {
			fmt.Fprintln(out, "\nPairing cancelled.")
			return nil
		}
		if now := time.Now(); !now.Before(nextPoll) {
			nextPoll = now.Add(pairStatusEvery)
			var s windowStatus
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
				pending, typed = windowStatus{}, typed[:0]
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
			case k == 0x03: // Ctrl+C in raw mode
				fmt.Fprintln(out, "\nPairing cancelled.")
				return nil
			case k == 0x1b:
				if i+1 < len(b) && (b[i+1] == '[' || b[i+1] == 'O') {
					// An escape sequence (arrow keys…): skip it.
					i += 2
					for i < len(b) && !(b[i] >= 0x40 && b[i] <= 0x7e) {
						i++
					}
					continue
				}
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
				if err := call(http.MethodPost, proto.PairingApprovePath, windowBody{Check: code, WindowID: w.WindowID}, nil); err != nil {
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
func sameWindow(s windowStatus, w windowOpened) bool {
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
func cancelWindow(call func(method, path string, body, result any) error, w windowOpened) {
	var s windowStatus
	if call(http.MethodGet, proto.PairingStatusPath, nil, &s) != nil || !sameWindow(s, w) {
		return
	}
	_ = call(http.MethodPost, proto.PairingCancelPath, windowBody{WindowID: w.WindowID}, nil)
}

// shareDaemonURL validates the address put in the share link: wss://, or
// ws:// to a literal loopback address or localhost; no credentials, query or
// fragment. An empty or root path becomes the WebSocket path.
func shareDaemonURL(raw string) (string, bool, error) {
	bad := errors.New("--public-url must be wss://HOST[:PORT]/PATH, or ws:// to a loopback address, without credentials, query or fragment")
	u, err := strictURL(raw)
	if err != nil {
		return "", false, bad
	}
	loopback := isLoopbackHost(u.Hostname())
	switch u.Scheme {
	case "wss":
	case "ws":
		if !loopback {
			return "", false, bad
		}
	default:
		return "", false, bad
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = proto.WSPath
	}
	return u.String(), loopback, nil
}

// shareWebURL validates the WebUI address: https://, or http:// only on a
// loopback address for development.
func shareWebURL(raw string) (string, error) {
	bad := errors.New("--web-url must be https://HOST[:PORT]/PATH (http:// only on loopback), without credentials, query or fragment")
	u, err := strictURL(raw)
	if err != nil {
		return "", bad
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", bad
		}
	default:
		return "", bad
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

// sharePrivateHTTP validates the --allow-private-http pair: ws://IP[:PORT]/PATH
// and http://IP[:PORT]/PATH on the same canonical RFC 1918 IPv4 address and
// the same effective port (80 when omitted). Nothing else is allowed.
func sharePrivateHTTP(rawDaemon, rawWeb string) (string, string, error) {
	bad := errors.New("--allow-private-http needs --public-url ws://PRIVATE-IP[:PORT]/PATH and --web-url http://PRIVATE-IP[:PORT]/PATH on the same private IPv4 address (10/8, 172.16/12, 192.168/16) and port, without credentials, query or fragment")
	d, err := strictURL(rawDaemon)
	if err != nil || d.Scheme != "ws" {
		return "", "", bad
	}
	w, err := strictURL(rawWeb)
	if err != nil || w.Scheme != "http" {
		return "", "", bad
	}
	if !privateIPv4(d.Hostname()) || d.Hostname() != w.Hostname() || effectivePort(d) != effectivePort(w) {
		return "", "", bad
	}
	if d.Path == "" || d.Path == "/" {
		d.Path = proto.WSPath
	}
	if w.Path == "" {
		w.Path = "/"
	}
	return d.String(), w.String(), nil
}

// privateIPv4 reports a canonical dotted IPv4 literal in an RFC 1918 range.
func privateIPv4(h string) bool {
	ip := net.ParseIP(h)
	if ip == nil || ip.To4() == nil || ip.To4().String() != h {
		return false
	}
	return ip.IsPrivate()
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		n, _ := strconv.Atoi(p)
		return strconv.Itoa(n)
	}
	return "80"
}

func strictURL(raw string) (*url.URL, error) {
	bad := errors.New("invalid URL")
	if raw == "" || strings.ContainsAny(raw, "?#@\\") {
		return nil, bad
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == unicode.ReplacementChar {
			return nil, bad
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return nil, bad
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return nil, bad
		}
	}
	return u, nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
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
