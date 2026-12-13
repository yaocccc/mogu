package proto

// Pairing and transport authentication. These shapes are independent of the
// request/response protocol (Version): they describe how a client obtains and
// presents its credential, not the RPC methods it may call afterwards.
//
// Two listeners exist:
//
//   - The private local socket (LocalSocketFile in the state directory, mode
//     0600) serves WSPath with the daemon's master token and the host-only
//     pairing control endpoints (Pairing*Path). Only the daemon host's user
//     can reach it.
//   - The public TCP listeners (loopback or private IPv4 addresses, see
//     Endpoint.URLs) serve HealthPath, WSPath and PairPath. Both WebSocket
//     paths require WSSubprotocol and Noise_NNpsk0_25519_ChaChaPoly_SHA256.
//     WSPath authenticates with an existing device credential: its stored
//     hash establishes the channel, then the device proves possession of the
//     credential inside that channel. No credential is sent in the upgrade.
//     The master token, query tokens and forwarded headers are not accepted.
//
// Pairing is started on the host: "open" creates a window of at most two
// minutes with a single-use, uniformly random seven-digit PIN (leading zeros
// kept; PairingOpened.Invite). Pairing is impossible while no window is open,
// and "open" answers 409 while one is still open or waiting. A client
// connects to PairPath, uses CPace with the PIN to establish the Noise PSK
// and sends PairRequest (Invite = the PIN) as its first encrypted message.
// The window admits at most five PAKE attempts across all clients. When the
// PIN matches, it is consumed and the daemon answers
// PairReply{State: PairPending, Check: "123456"}, an independent random
// six-digit check code; both sides show it and the host approves by entering
// it. Only then the same connection receives PairReply{State: PairApproved,
// Credential, DeviceID}. Any other outcome (wrong PIN, host cancel, expiry,
// disconnect, daemon shutdown) is PairReply{State: PairFailed} or a closed
// connection, without a reason. A consumed window cannot be reused.
//
// Every window has a random host-only WindowID, returned by open and status
// on the local socket only. PairingApprove and PairingCancel may carry it;
// when they do, they act only on that window and answer 409 otherwise, so a
// host tool waiting on an old window cannot approve or cancel a newer one.
// Without it they act on the current window (older host tools).
//
// Paired devices are stored per daemon instance in its private state
// directory, as DevicesFile (mode 0600). It holds only each device's ID,
// label, approval time and a SHA-256 hash of its credential, never PINs,
// check codes or credentials. Earlier versions kept the file in
// ~/.config/PairingConfigDir/PairingDevicesDir/<instance>/DevicesFile, where
// <instance> is the first 32 hex digits of SHA-256 of the absolute state
// directory; a daemon without DevicesFile in its state directory moves that
// file in once. Without a state directory (tests) devices are kept in memory.
const (
	// AuthVersion is the version of this transport authentication and
	// pairing scheme. It is reported by HealthPath and in pairing replies.
	AuthVersion = 2

	PairPath = "/pair"

	// LocalSocketFile is the private Unix socket in the state directory.
	LocalSocketFile = "daemon.sock"
	// Legacy location of paired devices, migrated into the state directory:
	// ~/.config/PairingConfigDir/PairingDevicesDir/<instance>/DevicesFile.
	PairingConfigDir  = "mogud"
	PairingDevicesDir = "pairing"
	// DevicesFile stores hashes of paired device credentials (mode 0600) in
	// the state directory.
	DevicesFile = "paired-devices.json"

	// DeviceCredentialPrefix starts every paired device credential.
	DeviceCredentialPrefix = "mogu_dev_"
	// WSSubprotocol is required on both public WebSocket endpoints.
	WSSubprotocol = "mogu.noise.v1"
	// Deprecated: the legacy credential-bearing protocol must never be offered.
	WSAuthSubprotocolPrefix = "mogu.auth."

	// Host-only pairing control on the local socket.
	PairingOpenPath    = "/pairing/open"    // POST → PairingOpened
	PairingStatusPath  = "/pairing/status"  // GET → PairingStatus
	PairingApprovePath = "/pairing/approve" // POST PairingApprove → PairedDevice
	PairingCancelPath  = "/pairing/cancel"  // POST [PairingCancel] → {}
	PairingDevicesPath = "/pairing/devices" // GET → PairingDevices
	PairingRevokePath  = "/pairing/revoke"  // POST PairingRevoke → {}
)

// Pairing states.
const (
	PairIdle     = "idle"     // no pairing window
	PairOpen     = "open"     // waiting for a client with the invite
	PairPending  = "pending"  // a client presented the invite; awaiting host approval
	PairApproved = "approved" // sent to the client with its credential
	PairFailed   = "failed"   // sent to the client on any failure
)

// PairRequest is the client's first application message on PairPath.
type PairRequest struct {
	Version int    `json:"version,omitempty"`
	Invite  string `json:"invite"`
	Label   string `json:"label"` // shown to the host; sanitized by the daemon
}

// PairReply is every application message the daemon sends on PairPath.
type PairReply struct {
	Version    int    `json:"version"`
	State      string `json:"state"`
	Check      string `json:"check,omitempty"`     // with PairPending
	ExpiresAt  int64  `json:"expiresAt,omitempty"` // Unix milliseconds, with PairPending
	Credential string `json:"credential,omitempty"`
	DeviceID   string `json:"deviceId,omitempty"`
}

type PairingOpened struct {
	Invite    string `json:"invite"`    // seven-digit PIN
	ExpiresAt int64  `json:"expiresAt"` // Unix milliseconds
	WindowID  string `json:"windowId"`  // host-only; see PairingApprove
}

type PairingStatus struct {
	State     string `json:"state"`              // PairIdle, PairOpen or PairPending
	WindowID  string `json:"windowId,omitempty"` // with PairOpen and PairPending
	Label     string `json:"label,omitempty"`    // with PairPending
	Check     string `json:"check,omitempty"`    // with PairPending
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

type PairingApprove struct {
	Check    string `json:"check"`
	WindowID string `json:"windowId,omitempty"` // when set, must name the current window
}

// PairingCancel is the optional body of PairingCancelPath.
type PairingCancel struct {
	WindowID string `json:"windowId,omitempty"` // when set, must name the current window
}

type PairedDevice struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Created int64  `json:"created,omitempty"` // Unix milliseconds
}

type PairingDevices struct {
	Devices []PairedDevice `json:"devices"`
}

type PairingRevoke struct {
	ID string `json:"id"`
}
