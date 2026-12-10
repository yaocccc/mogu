package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/proto"
)

// Host-initiated pairing (Sunshine/Moonlight style, started on the host):
// the host opens a short window with a single-use seven-digit PIN; a client
// presents the PIN on the public /pair socket and gets an independent
// six-digit check code that both sides display; the host approves by
// entering that code. Only then the waiting connection receives its own
// device credential. The daemon stores only a hash of each credential.
//
// Only one window exists at a time. Each window has a random host-only ID
// (returned on the local socket only), so a host tool that opened a window
// can never cancel or approve a later one.

const (
	pairWindowTTL     = 2 * time.Minute
	pairInviteGuesses = 5 // wrong PINs, from all clients, before the window closes
	pairInviteDigits  = 7
	pairMaxUnauth     = 4  // concurrent unauthenticated /pair connections
	pairLabelMax      = 64 // runes
	pairFirstFrame    = 10 * time.Second
	pairFrameLimit    = 1024
)

var (
	errPairNoWindow = errors.New("no pairing request is waiting")
	errPairBusy     = errors.New("a pairing window is already open")
	errPairWindow   = errors.New("pairing window does not match")
	errPairClosed   = errors.New("daemon is shutting down")
	errPairCheck    = errors.New("check code does not match")
	errPairUnknown  = errors.New("unknown device")
)

type deviceRecord struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Hash    string `json:"hash"` // hex SHA-256 of the credential
	Created int64  `json:"created"`
}

type pairResult struct {
	credential, id string
}

type pairClaim struct {
	label, check string
	result       chan pairResult // buffered: approval or closed on failure
}

type pairWindow struct {
	id       string   // host-only window ID
	invite   [32]byte // SHA-256 of the PIN
	expires  time.Time
	guesses  int
	pending  *pairClaim
	consumed bool // the invite was presented; it is never accepted again
}

type pairing struct {
	mu      sync.Mutex
	path    string // devices file; "" keeps devices in memory
	devices []deviceRecord
	window  *pairWindow
	unauth  int
	closed  bool // shutting down: no new windows or claims
	now     func() time.Time
}

func newPairing(stateDir string) (*pairing, error) {
	p := &pairing{now: time.Now}
	if stateDir == "" {
		return p, nil
	}
	path, err := pairingDevicesPath(stateDir)
	if err != nil {
		return nil, err
	}
	p.path = path
	st, err := os.Lstat(p.path)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || !ownedByUser(st) || st.Mode().Perm()&0077 != 0 || st.Size() > 1<<20 {
		return nil, errors.New("unsafe paired devices file (require a private regular file)")
	}
	data, err := os.ReadFile(p.path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Devices []deviceRecord `json:"devices"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, errors.New("malformed paired devices file")
	}
	for _, d := range file.Devices {
		if b, err := hex.DecodeString(d.Hash); err != nil || len(b) != sha256.Size || d.ID == "" {
			return nil, errors.New("malformed paired devices file")
		}
	}
	p.devices = file.Devices
	return p, nil
}

// save writes the device list atomically with mode 0600. Called under mu.
func (p *pairing) save(devices []deviceRecord) error {
	if p.path == "" {
		return nil
	}
	if devices == nil {
		devices = []deviceRecord{}
	}
	data, err := json.MarshalIndent(struct {
		Devices []deviceRecord `json:"devices"`
	}{devices}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p.path), ".devices-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		if _, err = f.Write(append(data, '\n')); err == nil {
			err = f.Sync()
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, p.path)
}

func credentialHash(credential string) [32]byte { return sha256.Sum256([]byte(credential)) }

// authenticate returns the device ID of a paired credential.
func (p *pairing) authenticate(credential string) (string, bool) {
	if !strings.HasPrefix(credential, proto.DeviceCredentialPrefix) || len(credential) > 256 {
		return "", false
	}
	sum := credentialHash(credential)
	p.mu.Lock()
	defer p.mu.Unlock()
	id := ""
	for _, d := range p.devices {
		want, _ := hex.DecodeString(d.Hash)
		if subtle.ConstantTimeCompare(sum[:], want) == 1 {
			id = d.ID
		}
	}
	return id, id != ""
}

// valid reports whether device id is still paired.
func (p *pairing) valid(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, d := range p.devices {
		if d.ID == id {
			return true
		}
	}
	return false
}

// expireLocked drops an expired window, failing its waiting client.
func (p *pairing) expireLocked() {
	if p.window != nil && !p.now().Before(p.window.expires) {
		p.closeWindowLocked()
	}
}

func (p *pairing) closeWindowLocked() {
	if w := p.window; w != nil && w.pending != nil {
		close(w.pending.result)
	}
	p.window = nil
}

// pairPIN is a uniformly random decimal PIN; leading zeros are kept.
func pairPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%07d", n.Int64()), nil
}

// open starts a window and returns its PIN. A window that is still open
// (or waiting for approval) is never replaced: errPairBusy.
func (p *pairing) open() (proto.PairingOpened, error) {
	invite, err := pairPIN()
	if err != nil {
		return proto.PairingOpened{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return proto.PairingOpened{}, errPairClosed
	}
	p.expireLocked()
	if p.window != nil {
		return proto.PairingOpened{}, errPairBusy
	}
	p.window = &pairWindow{id: rand.Text(), invite: sha256.Sum256([]byte(invite)), expires: p.now().Add(pairWindowTTL)}
	return proto.PairingOpened{Invite: invite, ExpiresAt: p.window.expires.UnixMilli(), WindowID: p.window.id}, nil
}

// matchLocked reports whether id names the current window; an empty id
// (an older host tool) matches whatever window there is.
func (p *pairing) matchLocked(id string) bool {
	if id == "" {
		return true
	}
	if p.window == nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(id), []byte(p.window.id)) == 1
}

// cancel closes the window named by id (or any window when id is empty).
func (p *pairing) cancel(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expireLocked()
	if !p.matchLocked(id) {
		return errPairWindow
	}
	p.closeWindowLocked()
	return nil
}

// shutdown closes any window and refuses new ones.
func (p *pairing) shutdown() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.closeWindowLocked()
}

func (p *pairing) status() proto.PairingStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expireLocked()
	w := p.window
	switch {
	case w == nil:
		return proto.PairingStatus{State: proto.PairIdle}
	case w.pending != nil:
		return proto.PairingStatus{State: proto.PairPending, WindowID: w.id, Label: w.pending.label, Check: w.pending.check, ExpiresAt: w.expires.UnixMilli()}
	}
	return proto.PairingStatus{State: proto.PairOpen, WindowID: w.id, ExpiresAt: w.expires.UnixMilli()}
}

// claim checks a PIN from a client. A match consumes the PIN and returns
// the waiting claim; wrong PINs from any client spend the window's shared
// guess budget. Without an open window nothing is accepted.
func (p *pairing) claim(invite, label string) (*pairClaim, time.Time, bool) {
	sum := sha256.Sum256([]byte(invite))
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expireLocked()
	w := p.window
	if p.closed || w == nil || w.consumed {
		return nil, time.Time{}, false
	}
	if subtle.ConstantTimeCompare(sum[:], w.invite[:]) != 1 {
		if w.guesses++; w.guesses >= pairInviteGuesses {
			p.closeWindowLocked()
		}
		return nil, time.Time{}, false
	}
	check, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		p.closeWindowLocked()
		return nil, time.Time{}, false
	}
	w.consumed = true
	w.pending = &pairClaim{label: cleanLabel(label), check: fmt.Sprintf("%06d", check.Int64()), result: make(chan pairResult, 1)}
	return w.pending, w.expires, true
}

// abandon ends a claim whose client is done: the single-use window closes
// and no later approval can reach it. If an approval was already handed
// over but not taken, it is returned so the caller can revoke the device.
func (p *pairing) abandon(c *pairClaim) (pairResult, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.window != nil && p.window.pending == c {
		p.closeWindowLocked()
		return pairResult{}, false
	}
	select {
	case res, ok := <-c.result:
		return res, ok
	default:
		return pairResult{}, false
	}
}

// approve pairs the waiting client when check matches its code. The device
// is saved before the credential is handed to the waiting connection.
// window, when set, must name the current window.
func (p *pairing) approve(check, window string) (proto.PairedDevice, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expireLocked()
	if !p.matchLocked(window) {
		return proto.PairedDevice{}, errPairWindow
	}
	w := p.window
	if w == nil || w.pending == nil {
		return proto.PairedDevice{}, errPairNoWindow
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(check)), []byte(w.pending.check)) != 1 {
		return proto.PairedDevice{}, errPairCheck
	}
	secret := make([]byte, 32)
	idBytes := make([]byte, 8)
	if _, err := rand.Read(secret); err != nil {
		return proto.PairedDevice{}, err
	}
	if _, err := rand.Read(idBytes); err != nil {
		return proto.PairedDevice{}, err
	}
	credential := proto.DeviceCredentialPrefix + base64.RawURLEncoding.EncodeToString(secret)
	sum := credentialHash(credential)
	rec := deviceRecord{ID: hex.EncodeToString(idBytes), Label: w.pending.label, Hash: hex.EncodeToString(sum[:]), Created: p.now().UnixMilli()}
	devices := append(append([]deviceRecord(nil), p.devices...), rec)
	if err := p.save(devices); err != nil {
		p.closeWindowLocked()
		return proto.PairedDevice{}, errors.New("cannot save paired devices")
	}
	p.devices = devices
	w.pending.result <- pairResult{credential: credential, id: rec.ID}
	w.pending = nil // delivered; closing the window must not fail it
	p.window = nil
	return proto.PairedDevice{ID: rec.ID, Label: rec.Label, Created: rec.Created}, nil
}

func (p *pairing) list() []proto.PairedDevice {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]proto.PairedDevice, 0, len(p.devices))
	for _, d := range p.devices {
		out = append(out, proto.PairedDevice{ID: d.ID, Label: d.Label, Created: d.Created})
	}
	return out
}

// revoke removes a device. Callers disconnect its peers afterwards; see
// Server.revokeDevice for the ordering that closes every connection.
func (p *pairing) revoke(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := -1
	for n, d := range p.devices {
		if d.ID == id {
			i = n
		}
	}
	if i < 0 {
		return errPairUnknown
	}
	devices := append(append([]deviceRecord(nil), p.devices[:i]...), p.devices[i+1:]...)
	if err := p.save(devices); err != nil {
		return errors.New("cannot save paired devices")
	}
	p.devices = devices
	return nil
}

// enter and leave bound the unauthenticated /pair connections.
func (p *pairing) enter() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unauth >= pairMaxUnauth {
		return false
	}
	p.unauth++
	return true
}

func (p *pairing) leave() {
	p.mu.Lock()
	p.unauth--
	p.mu.Unlock()
}

// cleanLabel keeps a short, printable, single-line device label.
func cleanLabel(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			continue
		}
		if unicode.IsSpace(r) {
			r = ' '
		}
		if n >= pairLabelMax {
			break
		}
		b.WriteRune(r)
		n++
	}
	if v := strings.Join(strings.Fields(b.String()), " "); v != "" {
		return v
	}
	return "device"
}
