// Package proto is the wire contract between the Mogu daemon (mogud) and
// its clients, including the TUI and Web UI. It contains only data types
// and names. It must not import daemon or client packages.
//
// # Transport
//
// One WebSocket per client at GET /ws, one JSON Frame per logical message.
// TCP uses encrypted binary records on both /ws and /pair (see pairing.go).
// Only the private Unix socket uses the daemon token and JSON text frames.
// URL query tokens are rejected. GET /healthz is unauthenticated and
// reports the protocol and authentication versions.
//
// # Frames
//
//	client -> daemon  request   {"id":N,"method":"...","params":{...}}
//	daemon -> client  response  {"id":N,"result":{...}} | {"id":N,"error":{...}}
//	daemon -> client  event     {"event":"...","data":{...}}
//
// Request IDs are chosen by the client, start at 1 and are unique per
// connection. Every request gets exactly one response. Unknown methods return
// CodeUnknownMethod; unknown events and unknown JSON fields must be ignored by
// the receiver, so the protocol can grow without breaking older peers.
//
// # Ordering
//
// Frames sent to one connection are totally ordered and consistent with the
// daemon's state: a response carrying a Snapshot is enqueued before any
// EventSessionPatch produced after that snapshot, and patches of one session
// carry consecutive Revision numbers. A client that observes a gap must
// resubscribe. A client too slow to drain its queue is disconnected; it
// reconnects and resubscribes, which is always safe.
//
// # State ownership
//
// The daemon owns backend processes, session writers, the projected
// transcript, queues, pending extension dialogs, statuses and run statistics
// of running sessions, and the project list. Clients own presentation state
// (scroll position, folds, theme, layout), which sessions they have open,
// the selected project and unsent drafts. See the method table for details.
package proto

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/view"
)

const (
	// Version is bumped only for incompatible changes.
	Version       = 2
	DefaultListen = "127.0.0.1:8765"
	WSPath        = "/ws"
	HealthPath    = "/healthz"

	// RPCSubprotocol is offered after Noise on TCP /ws, and alone on Unix /ws.
	RPCSubprotocol = "mogu.rpc.v2"
)

// Frame is the single envelope for requests, responses and events.
type Frame struct {
	ID     uint64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
	Event  string          `json:"event,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Reason optionally refines Code with a machine-readable cause, so a
	// client can explain it in its own language (e.g. WorkerTranscript*).
	Reason string `json:"reason,omitempty"`
}

func (e *Error) Error() string { return e.Message }

const (
	CodeBadRequest    = "bad_request"
	CodeConflict      = "conflict" // requested transcript revision is no longer current
	CodeUnknownMethod = "unknown_method"
	CodeNotFound      = "not_found" // unknown session handle, dialog or file
	CodeBusy          = "busy"      // the session is busy; only some methods support Force
	CodeReadOnly      = "read_only" // no usable writer (native writer unavailable or busy, history gap); not a cross-process lock
	CodeBackend       = "backend"   // the backend rejected the command or failed
	CodeUnknown       = "unknown"   // outcome unknown (timeout/EOF); never retried automatically
	CodeInternal      = "internal"
	CodeShuttingDown  = "shutting_down"
	CodeUnavailable   = "unavailable" // the data cannot be provided; Error.Reason says why
)

// Methods. The comment names the params and result types; "-" means an empty
// object. Session-scoped methods address a daemon handle (SessionInfo.Session).
//
// Ownership of state:
//
//   - The daemon owns running sessions: handles with a writer. They are
//     shared, so every client attached to one sees the same Snapshot and
//     patches. sessions.live lists exactly these.
//   - Which sessions a client shows as open (its tabs), and unsent drafts of
//     sessions that do not exist yet, are client state. The daemon does not
//     track or broadcast them.
//   - A cold handle presents native history without starting a writer.
//     After CodeNotFound or reconnect, negotiate features again on a new
//     connection and reopen by LogicalID. File is a fallback only for
//     compatible Pi file sessions.
//   - When the last subscriber leaves a running session with
//     session.unsubscribe, an idle session is stopped once the daemon has
//     confirmed it is idle; a busy one keeps running in the background and
//     stays in sessions.live until it has been idle for the daemon's idle
//     timeout. A dropped connection is not an unsubscribe: its sessions only
//     wait for that timeout, so a client can reconnect.
const (
	MethodClientEnableFeatures  = "client.enableFeatures"
	MethodSessionsHide          = "sessions.hide"
	MethodSessionsRestore       = "sessions.restore"
	MethodPluginsRun            = "plugins.run"            // PluginRunParams -> PluginRunResult
	MethodPluginsAct            = "plugins.act"            // PluginActParams -> PluginRunResult (pluginActionsV1)
	MethodPluginsList           = "plugins.list"           // - -> PluginList (pluginSettingsV1)
	MethodPluginsReload         = "plugins.reload"         // PluginReloadParams -> PluginList (pluginReloadV1)
	MethodPluginsSetEnabled     = "plugins.setEnabled"     // PluginSetEnabledParams -> PluginList (saves mogud.json, starts/stops only that plugin)
	MethodPluginsSetUsageSource = "plugins.setUsageSource" // PluginSetUsageSourceParams -> PluginList (pluginSettingsV1)
	MethodDaemonInfo            = "daemon.info"            // - -> DaemonInfo
	MethodDaemonReload          = "daemon.reload"          // - -> ReloadResult
	MethodDaemonShutdown        = "daemon.shutdown"        // - -> -   (graceful; stops all writers)

	MethodSessionsLive   = "sessions.live"   // - -> SessionsLive         (running sessions)
	MethodSessionsList   = "sessions.list"   // SessionsListParams -> SessionsListResult (history on disk)
	MethodSessionsDirs   = "sessions.dirs"   // DirsParams -> DirsResult  (recent project directories)
	MethodSessionsRename = "sessions.rename" // SessionsRenameParams -> - (open or closed session)
	MethodSessionsDelete = "sessions.delete" // SessionsDeleteParams -> - (open or closed session)

	// Projects are named directories on the daemon host: the daemon user's
	// project list (projects.json in its state directory). Every mutation returns the new list
	// and broadcasts EventProjectsChanged. The selected project is client state.
	MethodProjectsList   = "projects.list"   // - -> ProjectsResult
	MethodProjectsAdd    = "projects.add"    // ProjectAddParams -> ProjectsResult
	MethodProjectsUse    = "projects.use"    // ProjectRef -> ProjectsResult (marks it most recently used)
	MethodProjectsRename = "projects.rename" // ProjectRenameParams -> ProjectsResult
	MethodProjectsPin    = "projects.pin"    // ProjectPinParams -> ProjectsResult
	MethodProjectsDelete = "projects.delete" // ProjectRef -> ProjectsResult (forgets the project; files are untouched)

	// MethodModelsPreview needs no Pi instance. It serves drafts and cold
	// sessions; entries are hints until a running session confirms them.
	MethodModelsPreview = "models.preview"

	// MethodUsagePlans returns the latest cached daemon-wide subscription
	// quotas (empty at first) and idempotently subscribes this connection to
	// usage.changed until usage.unsubscribe or disconnect.
	MethodUsagePlans       = "usage.plans"       // - -> UsagePlans
	MethodUsageUnsubscribe = "usage.unsubscribe" // - -> -
	// FeatureUsageSettings methods do not change the connection's subscription.
	MethodUsageSettings   = "usage.settings"   // - -> UsageSettings
	MethodUsageSetEnabled = "usage.setEnabled" // UsageSetEnabledParams -> UsageSettings
	MethodUsageSetSource  = "usage.setSource"  // UsageSetSourceParams -> UsageSettings
	// MethodAccountsList returns the latest cached public account metadata of
	// every backend instance (empty at first) and idempotently subscribes this
	// connection to accounts.changed until accounts.unsubscribe or disconnect.
	MethodAccountsList        = "accounts.list"        // - -> Accounts
	MethodAccountsUnsubscribe = "accounts.unsubscribe" // - -> -

	// Dashboard subscriptions are per connection, independent of sessions and cwd.
	// subscribe is idempotent and returns the current view.Dashboard before any
	// later full replacements. unsubscribe and disconnect release only this peer.
	// Optional DashboardSubscribeParams require FeaturePlugins.
	MethodDashboardSubscribe   = "dashboard.subscribe"   // [DashboardSubscribeParams] -> view.Dashboard
	MethodDashboardUnsubscribe = "dashboard.unsubscribe" // - -> -

	// Fast controls Pi's shared Fastmode extension. Native Codex uses SubmitParams.Speed.
	MethodFastGet = "fast.get" // - -> FastState
	MethodFastSet = "fast.set" // FastSetParams -> FastState

	MethodFSDirs    = "fs.dirs"    // FSDirsParams -> FSDirsResult   (directory completion on the daemon host)
	MethodFSFiles   = "fs.files"   // FSFilesParams -> FSFilesResult (@file completion inside a session cwd)
	MethodFSPreview = "fs.preview" // FSPreviewParams -> FSPreviewResult (FeatureFilePreview)
	MethodFSGit     = "fs.git"     // FSGitParams -> FSGitResult     (work tree summary of a directory, no session needed)

	MethodSessionNew         = "session.new"         // SessionNewParams -> SessionOpened
	MethodSessionOpen        = "session.open"        // SessionOpenParams -> SessionOpened (idempotent per file)
	MethodSessionClose       = "session.close"       // SessionCloseParams -> - (stops the writer for every client)
	MethodSessionSubscribe   = "session.subscribe"   // SessionRef -> Snapshot
	MethodSessionHistory     = "session.history"     // SessionHistoryParams -> SessionHistoryPage
	MethodSessionItemChunk   = "session.itemChunk"   // SessionItemChunkParams -> SessionItemChunk
	MethodSessionUnsubscribe = "session.unsubscribe" // SessionRef -> - (a client closing its tab)

	MethodSessionPrompt         = "session.prompt"         // PromptParams -> -
	MethodSessionAbort          = "session.abort"          // SessionRef -> -
	MethodSessionDequeue        = "session.dequeue"        // SessionRef -> DequeueResult
	MethodSessionCompact        = "session.compact"        // CompactParams -> -
	MethodSessionModels         = "session.models"         // SessionRef -> ModelsResult
	MethodSessionSetModel       = "session.setModel"       // SetModelParams -> -
	MethodSessionThinkingLevels = "session.thinkingLevels" // SessionRef -> ThinkingLevelsResult
	MethodSessionSetThinking    = "session.setThinking"    // SetThinkingParams -> -
	MethodSessionCommands       = "session.commands"       // SessionRef -> CommandsResult
	MethodSessionDialog         = "session.dialog"         // DialogResponse -> -
	// Read a named view from the current tool card.
	MethodSessionToolView = "session.toolView" // ToolViewParams -> ToolViewResult
	// Read-only child conversation of one Worker task; never starts Pi.
	MethodSessionWorkerTranscript = "session.workerTranscript" // WorkerTranscriptParams -> WorkerTranscript
	// Copy the conversation up to the end of one turn into a new session
	// file. The source session and its Pi are untouched; no Pi is started.
	MethodSessionFork = "session.fork" // SessionForkParams -> SessionForked
)

// Events pushed by the daemon.
const (
	// EventSessionsLive replaces the client's list of running sessions. Sent
	// to every connection whenever one starts, stops or changes a SessionInfo
	// field.
	EventSessionsLive = "sessions.live" // SessionsLive
	// EventProjectsChanged replaces the client's project list.
	EventProjectsChanged = "projects.changed"

	// EventPluginCommandsChanged replaces daemon.info's plugin commands and bindings.
	EventPluginCommandsChanged = "plugins.commandsChanged" // PluginCommands
	// EventPluginSidebarChanged replaces daemon.info's plugin sidebar items and footer.
	// Sent to every connection; it needs no dashboard.subscribe.
	EventPluginSidebarChanged = "plugins.sidebarChanged" // PluginSidebar
	// EventPluginPlanChanged replaces daemon.info's plan placement for
	// every connection, without sending any session data.
	EventPluginPlanChanged = "plugins.planChanged" // PluginPlan
	// EventPluginsChanged (PluginsChanged) invalidates plugins.list for every connection
	// after plugin or built-in quota switch changes.
	EventPluginsChanged = "plugins.changed"

	// EventUsageChanged replaces the whole UsagePlans list, subscribed peers only.
	EventUsageChanged = "usage.changed" // UsagePlans
	// EventUsageSettingsChanged invalidates usage.settings for every authenticated
	// connection. An open settings page can fetch the latest settings again.
	EventUsageSettingsChanged = "usage.settingsChanged" // {}
	// EventAccountsChanged replaces the whole Accounts list, subscribed peers only.
	EventAccountsChanged  = "accounts.changed"  // Accounts
	EventFastChanged      = "fast.changed"      // FastState
	EventDashboardChanged = "dashboard.changed" // view.Dashboard, subscribed peers only
	// EventSessionsChanged hints that history on disk changed (created,
	// renamed, deleted, new activity). Clients re-run sessions.list.
	EventSessionsChanged = "sessions.changed" // -
	// The following go only to connections subscribed to the session.
	EventSessionPatch  = "session.patch"  // Patch
	EventSessionNotify = "session.notify" // Notify
	EventSessionEditor = "session.editor" // EditorText (extension set_editor_text)
	// EventSessionClosed: the handle is gone (session deleted, or the Pi
	// instance of a session without any user or assistant message stopped;
	// the daemon removes such an empty session file). Stopping the Pi instance
	// of a session with a conversation only moves its handle back to PhaseCold.
	EventSessionClosed = "session.closed" // SessionClosed
)

// FeatureNativeHandoff advertises tab-local route selection and independent
// destination sessions. It requires the normal modelRoutesV1 negotiation.
const FeatureNativeHandoff = "nativeHandoff"
const FeatureModelRoutes = "modelRoutesV1"
const FeatureLogicalSessions = "logicalSessionsV1"
const FeaturePlugins = "pluginsV1"

// FeaturePluginActions adds optional interactive card rows and plugins.act.
// It requires no negotiation. Older clients continue to display card text.
const FeaturePluginActions = "pluginActionsV1"

// FeaturePluginBlocks adds structured cards, native views and host bindings.
const FeaturePluginBlocks = "pluginBlocksV1"

// FeaturePluginSettings is advertised in daemon.info.features and needs no
// client.enableFeatures. It adds plugins.list, plugins.setEnabled,
// plugins.setUsageSource and plugins.changed.
const FeaturePluginSettings = "pluginSettingsV1"

// FeatureUsageSettings advertises native quota settings and source selection.
const FeatureUsageSettings = "usageSettingsV1"

// FeaturePluginReload advertises per-plugin reload and runtime diagnostics.
const FeaturePluginReload = "pluginReloadV1"

// FeaturePluginPanels adds session-scoped plugins.run inputs and read-only panels.
const FeaturePluginPanels = "pluginPanelsV1"

// FeatureToolDisplay advertises resolved view.Item.Display on opt-in subscriptions.
const FeatureToolDisplay = "toolDisplayV1"

// FeatureToolViews advertises session.toolView for named tool card views.
const FeatureToolViews = "toolViewsV1"

// FeatureFilePreview advertises fs.preview; no client.enableFeatures required.
const FeatureFilePreview = "filePreviewV1"

// ReloadResult is returned to the caller after rereading the daemon's own
// mogud.json and local plugins. Only plugins, notify and handoff.maxBytes
// are reapplied. A bad configuration returns an error without changes.
type ReloadResult struct {
	Plugins []string `json:"plugins"` // sorted active IDs, including retained older versions
	Errors  []string `json:"errors"`  // one safe diagnostic per failed plugin; [] on full success
}

// PluginBinding maps a host semantic ID to a published command generation.
type PluginBinding struct {
	Command string `json:"command"` // pluginID.command
	ID      string `json:"id"`      // opaque generation ID
}

type PluginCommands struct {
	Bindings map[string]PluginBinding `json:"bindings,omitempty"`
	Commands []string                 `json:"commands"` // qualified names, [] when empty
}

// PluginWidget describes a registration, even when it currently has no
// visible rows. Kind and ID together identify a widget across reloads.
// Only titles are advertised here. Content still uses the original feeds.
type PluginWidget struct {
	Kind    string `json:"kind"` // card (Dashboard), meter (Dashboard), or sidebar
	ID      string `json:"id"`   // pluginId.name for cards and sidebar; pluginId or quota for meters
	Title   string `json:"title"`
	TitleZh string `json:"titleZh,omitempty"`
}

// PluginsChanged always invalidates plugins.list. A widgets array also
// replaces daemon.info.pluginWidgets, including [] to clear it. Older
// daemons and unrelated invalidations send {}.
type PluginsChanged struct {
	Widgets []PluginWidget `json:"widgets,omitzero"`
}

// PluginSidebar is a full replacement of the daemon-wide sidebar items,
// sorted by ID, and the optional footer. [] clears the items; an absent
// footer clears the footer. Both belong to the daemon, not a session.
type PluginSidebar struct {
	Items  []view.PluginCard  `json:"items"`
	Footer *view.PluginFooter `json:"footer,omitempty"`
}

// PluginPlan retains the legacy placement event for SessionMeta.Plan only.
// An empty placement hides that plan. Extension views are independent.
type PluginPlan struct {
	Placement string `json:"placement"`
}

// PluginInfo uses metadata from the active VM or the source's returned table.
// Reading metadata from disk executes top-level code without host APIs or
// lifecycle callbacks. Name defaults to ID. Enabled means listed in mogud.json,
// Active means a VM is running, Available means a safe readable source
// exists (which does not guarantee it loads).
type PluginInfo struct {
	ToolViews     []string `json:"toolViews,omitempty"`    // active declarations as driver:tool, not source code
	ToolViewRPCs  []string `json:"toolViewRPCs,omitempty"` // unique subsession RPC methods of active declarations
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	DescriptionZh string   `json:"descriptionZh,omitempty"`
	Enabled       bool     `json:"enabled"`
	Active        bool     `json:"active"`
	Available     bool     `json:"available"`
	Usage         bool     `json:"usage,omitempty"`         // legacy plugin flag; omitted by current daemons
	Version       string   `json:"version,omitempty"`       // source @version, when known
	ActiveVersion string   `json:"activeVersion,omitempty"` // version loaded by the running VM
	SourceChanged bool     `json:"sourceChanged,omitempty"` // readable source differs, even at the same version
	ConfigChanged bool     `json:"configChanged,omitempty"` // private group differs or cannot be read
	LoadError     string   `json:"loadError,omitempty"`     // last failed load: source, config, compile, setup or load
}

// PluginReloadParams selects one already configured plugin, never a path.
type PluginReloadParams struct {
	ID string `json:"id"`
}

// PluginList lists discovered and configured plugins sorted by ID.
type PluginList struct {
	Plugins      []PluginInfo        `json:"plugins"`
	UsageSources []PluginUsageSource `json:"usageSources,omitempty"`
}

// PluginUsageSource is a legacy source row returned by plugins.setUsageSource.
// ID is "quota" on current daemons; Label is display-only.
type PluginUsageSource struct {
	ID         string `json:"id"`
	InstanceID string `json:"instanceId"`
	Provider   string `json:"provider"`
	Item       string `json:"item"`
	Label      string `json:"label"`
	Enabled    bool   `json:"enabled"`
}

// PluginSetUsageSourceParams is UsageSetSourceParams plus the required ID "quota".
type PluginSetUsageSourceParams struct {
	ID         string `json:"id"`
	InstanceID string `json:"instanceId"`
	Provider   string `json:"provider"`
	Item       string `json:"item"`
	Enabled    bool   `json:"enabled"`
}

// PluginSetEnabledParams sets a target state, not a toggle. Enabled is
// required. The daemon never installs sources or accepts paths.
type PluginSetEnabledParams struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

type PluginRunParams struct {
	Blocks  bool   `json:"blocks,omitempty"`  // request native Open instead of fallback
	Binding string `json:"binding,omitempty"` // echo PluginBinding.ID only for host activation
	Name    string `json:"name"`              // pluginID.command
	Args    string `json:"args,omitempty"`
	// Only for an already subscribed session. Omit both fields on drafts.
	Session      string  `json:"session,omitempty"`
	BindingEpoch *uint64 `json:"bindingEpoch,omitempty"` // as displayed, including zero
}

// PluginActParams identifies an action in a published snapshot. Never replay a click.
type PluginActParams struct {
	Blocks   bool   `json:"blocks,omitempty"` // request native Open instead of fallback
	CardID   string `json:"cardId"`           // pluginID.card
	ActionID string `json:"actionId"`         // opaque, valid only while advertised
}

// PluginRunResult applies only to the requesting client. Editor is an
// unsent draft, never a prompt or an instruction to execute another command.
type PluginRunResult struct {
	Open   *view.PluginView `json:"open,omitempty"`
	Notify string           `json:"notify,omitempty"`
	Editor string           `json:"editor,omitempty"`
	Panel  *PluginPanel     `json:"panel,omitempty"` // plugins.run only
}

// PluginPanel is a one-shot, plain-text document. Navigation, selection and
// scrolling stay local to the requesting client. No callbacks or markup.
type PluginPanel struct {
	Title string           `json:"title"`
	Tabs  []PluginPanelTab `json:"tabs"`
}

type PluginPanelTab struct {
	Title  string             `json:"title"`
	Blocks []PluginPanelBlock `json:"blocks,omitempty"` // summary before items
	Items  []PluginPanelItem  `json:"items,omitempty"`
}

type PluginPanelItem struct {
	Title  string             `json:"title"`
	Value  string             `json:"value,omitempty"` // trailing label
	Detail []PluginPanelBlock `json:"detail"`
}

type PluginPanelBlock struct {
	Kind  string            `json:"kind"`            // heading, text, meter or table
	Text  string            `json:"text,omitempty"`  // meter label, heading or wrapped text
	Spans []view.PluginSpan `json:"spans,omitempty"` // optional styles for Text
	Value float64           `json:"value,omitempty"` // meter fraction [0,1]; absent = 0
	Rows  [][]string        `json:"rows,omitempty"`  // table: first row contains column headings
}

// DashboardSubscribeParams: Passive receives the same snapshots and
// dashboard.changed events but neither starts nor keeps history scans. It
// succeeds without history sources (then Failed is set, for plugin cards
// only). A repeated subscribe switches the mode. Absent = full subscription.
type DashboardSubscribeParams struct {
	Passive bool `json:"passive,omitempty"`
}

type ClientFeatures struct {
	Features []string `json:"features"`
}

type LogicalRef struct {
	LogicalID string `json:"logicalId"`
}

type ScanStatus struct {
	Instance string `json:"instance"`
	State    string `json:"state"`
	Scanning bool   `json:"scanning"`
	Complete bool   `json:"complete"`
}

type DaemonInfo struct {
	Features      []string `json:"features,omitempty"`
	Version       string   `json:"version"`
	BuildRevision string   `json:"buildRevision,omitempty"` // optional short Git revision of mogud
	Protocol      int      `json:"protocol"`
	PID           int      `json:"pid"`
	Hostname      string   `json:"hostname"`
	Home          string   `json:"home"`       // daemon user's home, for "~" display
	AgentDir      string   `json:"agentDir"`   // Pi agent directory in use
	DefaultCwd    string   `json:"defaultCwd"` // directory the daemon was started in
	StartedAt     int64    `json:"startedAt"`  // Unix milliseconds
	// Now is the daemon clock when the reply was built (Unix milliseconds).
	// Clients derive their clock offset from it for Dialog countdowns.
	Now int64 `json:"now"`

	PluginBindings map[string]PluginBinding `json:"pluginBindings,omitempty"`
	PluginCommands []string                 `json:"pluginCommands,omitempty"` // sorted qualified names
	PluginWidgets  []PluginWidget           `json:"pluginWidgets,omitzero"`   // active registrations, [] when empty, absent on older daemons
	// PluginSidebar (pluginsV1) lists sidebar cards sorted by ID;
	// later plugins.sidebarChanged events replace it. Absent = none.
	PluginSidebar []view.PluginCard `json:"pluginSidebar,omitempty"`
	// PluginFooter (pluginsV1) is the built-in quota footer, also replaced
	// by plugins.sidebarChanged. Absent = no meters or hover detail.
	PluginFooter *view.PluginFooter `json:"pluginFooter,omitempty"`
	// PlanPlacement (pluginsV1) enables legacy SessionMeta.Plan for "floating"
	// or "sidebar". It does not control Extensions. See plugins.planChanged.
	PlanPlacement string `json:"planPlacement,omitempty"`
}

// Phase is the lifecycle of the backend writer behind a handle.
type Phase string

const (
	// PhaseCold: native history loaded without a writer.
	// A backend may use a separate metadata process for reads.
	PhaseCold     Phase = "cold"
	PhaseStarting Phase = "starting"
	// PhaseLive: the daemon runs the session writer.
	PhaseLive     Phase = "live"
	PhaseStopping Phase = "stopping"
	// PhaseFailed: the writer failed to start or exited unexpectedly.
	// See SessionInfo.Error. Never replay an input with an unknown outcome.
	PhaseFailed Phase = "failed"
)

// Status is the user-facing activity summary of a handle.
type Status string

const (
	StatusIdle    Status = "idle"
	StatusWorking Status = "working" // a run or compaction is active
	StatusWaiting Status = "waiting" // a dialog awaits an answer
	StatusError   Status = "error"
)

// SessionInfo is the light summary used in lists.
type SessionInfo struct {
	SelectedRoute    string `json:"selectedRoute,omitempty"`
	SelectedThinking string `json:"selectedThinking,omitempty"`
	ActiveRoute      string `json:"activeRoute,omitempty"`
	SelectionVersion uint64 `json:"selectionVersion,omitempty"`
	BindingEpoch     uint64 `json:"bindingEpoch,omitempty"`
	LogicalID        string `json:"logicalId,omitempty"`
	ParentLogicalID  string `json:"parentLogicalId,omitempty"`
	Source           string `json:"source,omitempty"`
	Availability     string `json:"availability,omitempty"`
	// Hidden: the logical session is hidden (sessions.hide). A running hidden
	// session still appears in sessions.live; clients list it only with the
	// hidden sessions.
	Hidden bool `json:"hidden,omitempty"`
	// NativeDelete: the session has no File for this daemon, yet
	// sessions.delete with its LogicalID removes its native history (a single
	// native Pi history). See also DeleteAll for other native histories.
	NativeDelete bool `json:"nativeDelete,omitempty"`
	// DeleteAll is an opaque confirmation value for permanent deletion of
	// all native members, including Codex-spawned descendant threads.
	DeleteAll string `json:"deleteAll,omitempty"`
	Session   string `json:"session"`  // daemon handle, stable for the daemon's lifetime
	NativeID  string `json:"nativeId"` // Pi session id; empty until known
	File      string `json:"file"`     // absolute session file on the daemon host; empty for unsaved
	Name      string `json:"name"`     // user/auto assigned name; may be empty
	Title     string `json:"title"`    // display title: name, else first user message, else "New session"
	Cwd       string `json:"cwd"`
	Phase     Phase  `json:"phase"`
	Status    Status `json:"status"`
	Error     string `json:"error,omitempty"`
	// ReadOnly: the session cannot be written now (no usable native writer,
	// history gap). Writes by other processes are not detected.
	ReadOnly bool   `json:"readOnly,omitempty"`
	Owner    string `json:"owner,omitempty"` // human readable owner, e.g. "PID 1234"; only older daemons set it
	Modified int64  `json:"modified"`        // Unix milliseconds of last activity
	// WorkingStartedAt is the daemon-clock start (Unix milliseconds) of the
	// current active run; 0 when no run is active or the daemon predates it.
	WorkingStartedAt int64 `json:"workingStartedAt,omitempty"`
}

// ExtensionView retains the legacy read-only backend stream format.
// Key identifies the stream. Revision is monotonic within that live stream,
// not a Patch revision. Renderer is chosen by configuration, never by Data.
// Unknown renderers and malformed payloads must be ignored by clients.
type ExtensionView struct {
	Key      string          `json:"key"`
	Renderer string          `json:"renderer"`
	Revision uint64          `json:"revision"`
	Data     json.RawMessage `json:"data"`
}

// SessionMeta is everything about a session except its transcript items.
// When present in a Patch it replaces the client's copy wholesale.
type SessionMeta struct {
	PendingOperations []OperationStatus `json:"pendingOperations,omitempty"`
	// QueuedPreviews is display-only, keyed by operation ID for next-turn
	// inputs still in this session's in-memory queue. Never replay a preview.
	QueuedPreviews map[string]QueuedPreview `json:"queuedPreviews,omitempty"`
	QueuePaused    bool                     `json:"queuePaused,omitempty"`
	// SwitchState is the short-lived routing state of the logical session:
	// "waiting" (a queued input waits for the current turn), "preparing"
	// (the target binding is being prepared), "transferring" (a handoff is in
	// flight), "dispatching" (an input is being sent), "blocked" (the queue
	// is paused or writes are refused) or "unknown" (an operation's outcome
	// is unconfirmed). Empty when none applies.
	SwitchState string `json:"switchState,omitempty"`
	// Intents lists what a plain input may be submitted as right now, a
	// subset of "steer", "followUp" and "next". Absent when unknown: a
	// client then submits "next".
	Intents []string `json:"intents,omitempty"`
	SessionInfo
	Busy       bool              `json:"busy"`
	Compacting bool              `json:"compacting"`
	Model      view.ModelInfo    `json:"model"`
	Thinking   string            `json:"thinking"`
	Fast       string            `json:"fast,omitempty"` // effective mode on this live Pi; empty if unsupported
	Stats      view.Stats        `json:"stats"`
	Steering   []string          `json:"steering,omitempty"` // queued steering messages
	FollowUp   []string          `json:"followUp,omitempty"` // queued follow-up messages
	Working    view.Working      `json:"working"`
	Dialogs    []Dialog          `json:"dialogs,omitempty"` // pending, oldest first
	Statuses   map[string]string `json:"statuses,omitempty"`
	Widgets    []Widget          `json:"widgets,omitempty"`
	Plan       []view.PlanStep   `json:"plan,omitempty"`       // legacy plan snapshots
	Extensions []ExtensionView   `json:"extensions,omitempty"` // full replacement, not a delta
	// Git describes the work tree at Cwd; nil when Cwd is not inside a Git
	// repository or the status is unknown. The daemon refreshes it when the
	// session is opened or subscribed to and whenever a run settles.
	Git          *view.GitStatus `json:"git,omitempty"`
	MessageCount int             `json:"messageCount"`
}

type QueuedPreview struct {
	Text       string `json:"text,omitempty"` // bounded excerpt, may end in an ellipsis
	ImageCount int    `json:"imageCount,omitempty"`
}

// Dialog is a pending extension or native UI request. For native requests
// only negotiated subscribers see the dialog; answers must echo its epoch
// and opaque id. The first valid answer claims this occurrence.
type Dialog struct {
	// TrustDirectory is the exact daemon-side session cwd offered for persistent trust.
	TrustDirectory string `json:"trustDirectory,omitempty"`

	BindingEpoch uint64   `json:"bindingEpoch,omitempty"`
	ID           string   `json:"id"`
	Method       string   `json:"method"` // select | confirm | input | editor
	Title        string   `json:"title,omitempty"`
	Message      string   `json:"message,omitempty"`
	Options      []string `json:"options,omitempty"`
	Placeholder  string   `json:"placeholder,omitempty"`
	Prefill      string   `json:"prefill,omitempty"`
	TimeoutMS    int      `json:"timeoutMs,omitempty"`
	Created      int64    `json:"created"` // Unix milliseconds
	// Raw is the original request, for clients that implement enhanced views
	// of known third-party dialogs (for example title "pi-goui:ask-question:v1").
	Raw json.RawMessage `json:"raw,omitempty"`
}

type Widget struct {
	Key       string   `json:"key"`
	Lines     []string `json:"lines"`
	Placement string   `json:"placement,omitempty"` // aboveEditor (default) | belowEditor
}

type SessionRef struct {
	Session  string `json:"session"`
	MaxBytes int    `json:"maxBytes,omitempty"` // subscribe only: opt in to a bounded transcript suffix
	// LazyToolDetails only applies to subscriptions with MaxBytes > 0.
	// Fetch the originals of toolSummary items explicitly via session.itemChunk.
	LazyToolDetails bool `json:"lazyToolDetails,omitempty"`
	// ToolDisplay requests resolved tool presentations for this subscription,
	// including history, patches and full item fetches. No effect on approvals.
	ToolDisplay bool `json:"toolDisplay,omitempty"`
	// BindingEpoch and Operation are for session.abort only, both optional:
	// the writer generation (SessionInfo.BindingEpoch) and the running
	// operation the client showed when the user asked to stop. When either
	// no longer matches, the daemon stops nothing and answers unavailable
	// with reason "stale_binding" or "stale_operation". Absent: the request
	// applies to whatever is running.
	BindingEpoch *uint64 `json:"bindingEpoch,omitempty"`
	Operation    string  `json:"operation,omitempty"`
}

type SessionHistoryParams struct {
	Session  string `json:"session"`
	Before   int    `json:"before"` // exclusive absolute item index
	Revision uint64 `json:"revision"`
	MaxBytes int    `json:"maxBytes,omitempty"`
}

type SessionHistoryPage struct {
	Revision uint64      `json:"revision"`
	ItemBase int         `json:"itemBase"`
	Items    []view.Item `json:"items"`
}

type SessionItemChunkParams struct {
	Session  string `json:"session"`
	Index    int    `json:"index"`
	Revision uint64 `json:"revision"`
	Offset   int    `json:"offset"` // bytes of the original encoded item
}

type SessionItemChunk struct {
	Revision uint64 `json:"revision"`
	Data     []byte `json:"data"` // base64 on the wire
	Next     int    `json:"next"` // byte offset
	Done     bool   `json:"done"`
}

type SessionsLive struct {
	Sessions []SessionInfo `json:"sessions"` // in open order
}

type SessionsListParams struct {
	// LogicalIDs requests up to 200 visible summaries across projects.
	// Use alone or with Indexed, after logicalSessionsV1 negotiation. Match by ID, not order.
	LogicalIDs []string `json:"logicalIds,omitempty"`
	// Indexed lists use the catalog and in-memory summaries only. Both filters
	// imply Indexed. Requires logicalSessionsV1; default page size is 20.
	Indexed bool   `json:"indexed,omitempty"`
	Query   string `json:"query,omitempty"`  // case-insensitive substring of name, firstMessage, cwd, nativeId or logicalId
	Source  string `json:"source,omitempty"` // exact SessionSummary.Source
	Hidden  bool   `json:"hidden,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
	Refresh bool   `json:"refresh,omitempty"`
	Cwd     string `json:"cwd,omitempty"`   // only sessions of this project directory; empty = all
	Limit   int    `json:"limit,omitempty"` // newest first; 0 = daemon default
}

// UsagePlans belongs to daemon-host logins, not a session. Each plan names
// its source instance and provider; no credentials, usernames or account
// identifiers are transmitted. Plans is empty when none are available.
type UsagePlans struct {
	Plans []view.PlanQuota `json:"plans"`
}

// UsageSettings reports the saved preference even when quota tracking is
// unavailable (for example, --no-plan-usage). Sources is the discovered
// directory, always an array, never null.
type UsageSettings struct {
	Available bool          `json:"available"`
	Enabled   bool          `json:"enabled"`
	Sources   []UsageSource `json:"sources"`
}

// UsageSource is identified by instanceId, provider and item. Label is display-only.
type UsageSource struct {
	InstanceID string `json:"instanceId"`
	Provider   string `json:"provider"`
	Item       string `json:"item"`
	Label      string `json:"label"`
	Enabled    bool   `json:"enabled"`
}

type UsageSetEnabledParams struct {
	Enabled bool `json:"enabled"`
}

type UsageSetSourceParams struct {
	InstanceID string `json:"instanceId"`
	Provider   string `json:"provider"`
	Item       string `json:"item"`
	Enabled    bool   `json:"enabled"`
}

// Accounts lists public login metadata per backend instance and provider.
// No credentials, account IDs or file paths. Empty when none are known.
type Accounts struct {
	Accounts []view.Account `json:"accounts"`
}

// Project is a named directory on the daemon host.
type Project struct {
	Name     string `json:"name"`
	Cwd      string `json:"cwd"`
	Pinned   bool   `json:"pinned,omitempty"`
	LastUsed uint64 `json:"lastUsed,omitempty"` // larger = used more recently
}

// ProjectsResult is the whole list, pinned first, then by recent use.
type ProjectsResult struct {
	Projects []Project `json:"projects"`
}

// ProjectAddParams: Cwd must be an existing directory on the daemon host.
type ProjectAddParams struct {
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

// ProjectRef addresses a project by the values the client last saw. A ref
// that no longer matches any project returns CodeNotFound. Ambiguous
// references and edits creating a duplicate pair return CodeBadRequest.
type ProjectRef struct {
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

type ProjectRenameParams struct {
	ProjectRef
	NewName string `json:"newName"`
}

type ProjectPinParams struct {
	ProjectRef
	Pinned bool `json:"pinned"`
}

// ModelsPreviewParams selects what to preview: the settings a new session in
// Cwd would start with, or, when File is set, those recorded in that session.
type ModelsPreviewParams struct {
	Cwd  string `json:"cwd,omitempty"`
	File string `json:"file,omitempty"`
}

type ModelPreview struct {
	view.ModelInfo
	Levels []string `json:"levels,omitempty"` // known thinking levels; empty = unknown
}

type ModelsPreviewResult struct {
	Routes []ModelRoute `json:"routes,omitempty"`
	// DefaultRoute is the route a new draft starts with when the user has
	// not chosen one (from the daemon's defaultBackend); empty when none.
	DefaultRoute string         `json:"defaultRoute,omitempty"`
	Current      view.ModelInfo `json:"current"`  // zero when unknown
	Thinking     string         `json:"thinking"` // empty when unknown
	Models       []ModelPreview `json:"models"`
	Available    []ModelPreview `json:"available,omitempty"` // full catalog for the all-models view
}

// SessionSummary describes a session file on disk.
type SessionSummary struct {
	SelectedRoute    string `json:"selectedRoute,omitempty"`
	SelectionVersion uint64 `json:"selectionVersion,omitempty"`
	LogicalID        string `json:"logicalId,omitempty"`
	ParentLogicalID  string `json:"parentLogicalId,omitempty"`
	Source           string `json:"source,omitempty"`
	Availability     string `json:"availability,omitempty"`
	// NativeDelete has the meaning of SessionInfo.NativeDelete.
	NativeDelete bool `json:"nativeDelete,omitempty"`
	// DeleteAll is an opaque confirmation value for permanent deletion of
	// all native members, including Codex-spawned descendant threads.
	DeleteAll    string `json:"deleteAll,omitempty"`
	File         string `json:"file"`
	NativeID     string `json:"nativeId"`
	Name         string `json:"name,omitempty"`
	FirstMessage string `json:"firstMessage,omitempty"`
	Cwd          string `json:"cwd"`
	Modified     int64  `json:"modified"` // Unix milliseconds
	// ParentFile is the session file this one was forked from, if any. Clients
	// use it to group a list into threads.
	ParentFile string `json:"parentFile,omitempty"`
	Session    string `json:"session,omitempty"` // handle of the running session, if any
	Status     Status `json:"status,omitempty"`  // of the running session
}

type SessionsListResult struct {
	Total         int              `json:"total"`                   // matches before paging, including zero
	TitlesPending bool             `json:"titlesPending,omitempty"` // background titles may change the matches
	Next          string           `json:"next,omitempty"`
	Discovery     []ScanStatus     `json:"discovery,omitempty"`
	Sessions      []SessionSummary `json:"sessions"`
}

type DirsParams struct {
	Limit int `json:"limit,omitempty"`
}

type DirsResult struct {
	Discovery []ScanStatus `json:"discovery,omitempty"`
	Dirs      []string     `json:"dirs"` // existing directories, most recent first
}

type SessionsRenameParams struct {
	LogicalID string `json:"logicalId,omitempty"`
	File      string `json:"file"`
	Name      string `json:"name"`
}

type SessionsDeleteParams struct {
	// Give exactly one of File, LogicalID or ArchivedID. Both ID forms need
	// logicalSessionsV1. Without DeleteAll only a single native Pi history
	// can be deleted by ID.
	LogicalID string `json:"logicalId,omitempty"`
	// ArchivedID is a logical ID conditional on the session still being hidden.
	// Never fall back to File or LogicalID on refusal.
	ArchivedID string `json:"archivedId,omitempty"`
	File       string `json:"file"`
	// DeleteAll echoes the selected row's value after explicit confirmation.
	// Never send with File. A changed member set requires fresh confirmation.
	DeleteAll string `json:"deleteAll,omitempty"`
	// Force applies only to deletion by file (a busy legacy run is aborted).
	Force bool `json:"force,omitempty"`
}

type FSDirsParams struct {
	// Path is an absolute or "~"-prefixed partial path typed by the user.
	Path string `json:"path"`
}

type FSDirsResult struct {
	Dir     string   `json:"dir"`     // resolved absolute parent directory
	Entries []string `json:"entries"` // names of sub-directories matching the typed prefix
	Exists  bool     `json:"exists"`  // Path itself is an existing directory
}

type FSGitParams struct {
	WithLines bool   `json:"withLines,omitempty"` // include worktree line counts for Dashboard
	Cwd       string `json:"cwd"`                 // absolute directory on the daemon host; empty = DaemonInfo.DefaultCwd
}

type FSGitResult struct {
	Git *view.GitStatus `json:"git,omitempty"` // nil when not a Git work tree
}

// FSPreviewParams requires a current subscription on this connection.
type FSPreviewParams struct {
	Session      string  `json:"session"`
	BindingEpoch *uint64 `json:"bindingEpoch"` // required as displayed, including zero
	Path         string  `json:"path"`         // relative to the session cwd or absolute inside it
}

// FSPreviewResult contains untrusted file bytes, not a URL. Clients must
// isolate HTML and SVG from their own origin and network resources.
type FSPreviewResult struct {
	Path     string `json:"path"` // canonical cwd-relative path
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"` // standard padded base64
}

// FSFilesParams searches a session's cwd, or Cwd when Session is empty (a
// client draft): absolute or "~"; empty = DaemonInfo.DefaultCwd.
type FSFilesParams struct {
	Session string `json:"session"`
	Cwd     string `json:"cwd,omitempty"`
	Query   string `json:"query"`
	Limit   int    `json:"limit,omitempty"`
	// Fuzzy asks for a case-insensitive, in-order subsequence match ("gitn"
	// finds ".gitignore"), file names ranked before full paths. Omitted:
	// a case-insensitive substring of the path, as older daemons do.
	Fuzzy bool `json:"fuzzy,omitempty"`
}

type FSFilesResult struct {
	Files []string `json:"files"` // paths relative to the searched cwd; directories end with "/"
	// Fuzzy echoes a fuzzy request a daemon honored (also for an empty
	// query). Absent from an older daemon: the files are substring matches.
	Fuzzy bool `json:"fuzzy,omitempty"`
}

// SessionNewParams creates a native session. Clients keep a draft locally
// until the first send. If routed creation has an uncertain outcome, query
// operations.get with the original CreationID before taking further action.
type SessionNewParams struct {
	CreationID string `json:"creationId,omitempty"`
	RouteID    string `json:"routeId,omitempty"`
	Cwd        string `json:"cwd"` // must exist on the daemon host; empty = DaemonInfo.DefaultCwd
	// Optional settings chosen while the session was a draft, applied before
	// the method returns. Failing to apply them fails the method.
	Provider string `json:"provider,omitempty"`
	ModelID  string `json:"modelId,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}

type SessionOpenParams struct {
	LogicalID string `json:"logicalId,omitempty"`
	File      string `json:"file"`
}

type SessionOpened struct {
	Session SessionInfo `json:"session"`
}

type SessionCloseParams struct {
	Session string `json:"session"`
	// Force stops a busy writer; without it a busy handle returns CodeBusy.
	Force bool `json:"force,omitempty"`
	// BindingEpoch is optional: the writer generation the client showed. A
	// forced close whose generation is no longer current stops nothing and
	// answers unavailable with reason "stale_binding".
	BindingEpoch *uint64 `json:"bindingEpoch,omitempty"`
}

// Snapshot is the state of one session at Revision. A segmented user or gap
// block at a handoff boundary may carry view.SegmentDetails in Item.Details.
// A window beginning later in that segment need not include its boundary.
type Snapshot struct {
	ItemBase int         `json:"itemBase,omitempty"` // absolute index of Items[0]
	Revision uint64      `json:"revision"`
	Meta     SessionMeta `json:"meta"`
	Items    []view.Item `json:"items"` // logical ordering includes any explicit history-gap blocks
}

// Patch moves a subscribed client from Revision-1 to Revision. Apply in this
// order: Meta, then Items, then Deltas.
type Patch struct {
	WindowReset bool         `json:"windowReset,omitempty"` // replace a window via subscribe instead of applying this patch
	Session     string       `json:"session"`
	Revision    uint64       `json:"revision"`
	Meta        *SessionMeta `json:"meta,omitempty"`
	Items       *ItemsPatch  `json:"items,omitempty"`
	Deltas      []ItemDelta  `json:"deltas,omitempty"`
}

// ItemsPatch replaces the tail of the transcript: items[Start:] = Items.
// An empty Items truncates. Start is never greater than the client's length.
type ItemsPatch struct {
	Start int         `json:"start"`
	Items []view.Item `json:"items"`
}

// ItemDelta appends streamed text to an existing item. ID guards against
// applying a delta to the wrong item; on mismatch the client resubscribes.
type ItemDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Text     string `json:"text,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}

type PromptParams struct {
	Session string       `json:"session"`
	Text    string       `json:"text"`
	Images  []view.Image `json:"images,omitempty"`
	// Behavior applies only while the session is busy: "steer" (default)
	// interrupts at the next boundary, "followUp" waits for the run to end.
	Behavior string `json:"behavior,omitempty"`
}

const (
	BehaviorSteer    = "steer"
	BehaviorFollowUp = "followUp"
)

type DequeueResult struct {
	Steering []string `json:"steering,omitempty"`
	FollowUp []string `json:"followUp,omitempty"`
}

type CompactParams struct {
	Session      string `json:"session"`
	Instructions string `json:"instructions,omitempty"`
}

// FastState contains the daemon instance's desired mode. Empty Levels means
// unavailable. For a live session use SessionMeta.Fast for its actual mode.
type FastState struct {
	Level  string   `json:"level"`
	Levels []string `json:"levels,omitempty"`
}

type FastSetParams struct {
	Level string `json:"level"`
}

type ModelsResult struct {
	Routes  []ModelRoute     `json:"routes,omitempty"`
	Scoped  []view.ModelInfo `json:"scoped,omitempty"` // enabled subset, if configured
	Models  []view.ModelInfo `json:"models"`
	Current view.ModelInfo   `json:"current"`
}

type SetModelParams struct {
	Session  string `json:"session"`
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

type ThinkingLevelsResult struct {
	Levels  []string `json:"levels"`
	Current string   `json:"current"`
}

// ToolViewParams identifies an action on a parent tool item.
type ToolViewParams struct {
	Session      string  `json:"session"`
	BindingEpoch *uint64 `json:"bindingEpoch"` // required as displayed, including zero
	Item         string  `json:"item"`         // parent view.Item.ID
	Target       string  `json:"target"`       // current view.DisplayAction.ID
}

type ToolViewResult struct {
	Open       view.PluginView   `json:"open"`
	Transcript *view.DisplayOpen `json:"transcript,omitempty"` // offer a separate, explicit recording read
}

// WorkerTranscriptParams addresses one Worker task recording of a running
// session, either by its descriptor ID (details.tasks[].transcript.id of a
// Worker tool item in the session's transcript) or by ToolID (the item's
// ToolID) and Task (details.tasks[].index). Only recordings declared by the
// session's current transcript are served; no path is ever accepted.
type WorkerTranscriptParams struct {
	Session string `json:"session"`
	ID      string `json:"id,omitempty"`
	ToolID  string `json:"toolId,omitempty"`
	Task    *int   `json:"task,omitempty"`
	// BindingEpoch identifies the writer displayed by a routed client. Required after rebinding.
	BindingEpoch *uint64 `json:"bindingEpoch,omitempty"`
	// Revision is the last one the client holds; 0 asks for everything.
	Revision uint64 `json:"revision,omitempty"`
}

// WorkerTranscript is the task's own conversation as display items (the
// fork's inherited history is left out). Poll with the last Revision while
// Ended is false; an unchanged recording replies only {id, revision,
// unchanged:true} with the current Busy and Ended. Revisions are unique
// within one daemon run.
type WorkerTranscript struct {
	ID        string `json:"id"`
	Revision  uint64 `json:"revision"`
	Unchanged bool   `json:"unchanged,omitempty"`
	// Items is absent when unchanged or still empty. Omitted counts leading
	// items left out to keep the reply bounded.
	Items   []view.Item `json:"items,omitempty"`
	Omitted int         `json:"omitted,omitempty"`
	Model   string      `json:"model,omitempty"`  // task model, e.g. "provider/id"
	Busy    bool        `json:"busy"`             // the task is producing records
	Ended   bool        `json:"ended"`            // no further records are expected
	Status  string      `json:"status,omitempty"` // terminal status of the recording, as Worker reports it
	// Incomplete marks a recording without a complete terminal record or
	// whose reading failed after content was shown; Reason (a
	// WorkerTranscript* value) is set for a failed read, Error is the
	// backend's untranslated detail.
	Incomplete bool   `json:"incomplete,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Error.Reason values of session.workerTranscript (Code CodeUnavailable),
// also used in WorkerTranscript.Reason.
const (
	WorkerTranscriptNotLive     = "not_live"     // the session has no running Pi; nothing was started
	WorkerTranscriptUnsupported = "unsupported"  // Pi lacks the extension bridge or the Worker reader
	WorkerTranscriptNotRecorded = "not_recorded" // the task saved no recording
	WorkerTranscriptMissing     = "missing"      // the recording is gone or was cleaned up
	WorkerTranscriptDenied      = "denied"       // the backend may not read the recording
	WorkerTranscriptInvalid     = "invalid"      // malformed descriptor, response or records
	WorkerTranscriptFailed      = "failed"       // the read failed or timed out
)

// SessionForkParams names the turn to fork from by its user message: Entry
// is that message's item ID in the session's transcript (the part before
// "/" is enough for Pi). Codex keeps the whole completed native turn.
type SessionForkParams struct {
	Session string `json:"session"`
	Entry   string `json:"entry"`
	// AllowLogical accepts a logical fork after logical sessions and model routes were negotiated.
	AllowLogical bool `json:"allowLogical,omitempty"`
}

// SessionForked describes a cold fork. Use session.open with File (Pi)
// or LogicalID (Codex). Every client also gets sessions.changed.
type SessionForked struct {
	LogicalID       string `json:"logicalId,omitempty"`
	ParentLogicalID string `json:"parentLogicalId,omitempty"`
	File            string `json:"file"`
	NativeID        string `json:"nativeId"`
	Name            string `json:"name"`
	Cwd             string `json:"cwd"`
	ParentFile      string `json:"parentFile"`
	Turn            int    `json:"turn"` // 1-based number of the forked turn
}

// Error.Reason values of session.fork (Code CodeUnavailable). A session
// without a usable native writer fails with CodeReadOnly instead.
const (
	ForkBusyTurn        = "fork_busy_turn"        // that turn is still running
	ForkIncompleteReply = "fork_incomplete_reply" // its reply did not finish (error, abort or open tool call)
	ForkChanged         = "fork_changed"          // the conversation changed meanwhile; choose again
	ForkNoTurn          = "fork_no_turn"          // Entry is not a user message of the current branch
	ForkFailed          = "fork_failed"           // reading the source or writing the new file failed
)

type SetThinkingParams struct {
	Session string `json:"session"`
	Level   string `json:"level"`
}

type Command struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"` // extension | prompt | skill
}

type CommandsResult struct {
	Commands []Command `json:"commands"`
}

// DialogResponse answers a pending Dialog. Exactly one of Value, Confirmed or
// Cancelled is meaningful, by dialog method: select/input/editor use Value,
// confirm uses Confirmed, any dialog may be Cancelled.
type DialogResponse struct {
	// TrustDirectory accepts the offered directory, never a client-provided path.
	TrustDirectory bool `json:"trustDirectory,omitempty"`
	// Decode legacy requests only to reject them; they never imply persistence.
	TrustSession bool    `json:"trustSession,omitempty"`
	BindingEpoch *uint64 `json:"bindingEpoch,omitempty"`
	Session      string  `json:"session"`
	Dialog       string  `json:"dialog"`
	Value        *string `json:"value,omitempty"`
	Confirmed    *bool   `json:"confirmed,omitempty"`
	Cancelled    bool    `json:"cancelled,omitempty"`
}

type Notify struct {
	Session string `json:"session"`
	Level   string `json:"level"` // info | warning | error
	Message string `json:"message"`
	// Code and Params, when present, name a known fact (view.Notice*) so a
	// client can show it in its own language; Message stays the fallback
	// for clients that do not know the code.
	Code   string             `json:"code,omitempty"`
	Params *view.NoticeParams `json:"params,omitempty"`
}

type EditorText struct {
	Session string `json:"session"`
	Text    string `json:"text"`
}

type SessionClosed struct {
	Session string `json:"session"`
	Reason  string `json:"reason,omitempty"`
}

// Endpoint is the discovery record the daemon writes (mode 0600) to
// <state dir>/daemon.json while it runs, so local clients can connect without
// flags. The default state dir is ~/.config/mogu (override: MOGU_STATE_DIR).
type Endpoint struct {
	PID int `json:"pid"`
	// URL is the first loopback listen address (e.g. ws://127.0.0.1:8765/ws),
	// or the first listen address when none is loopback (display).
	URL string `json:"url"`
	// URLs lists every TCP listen address (loopback or private IPv4) in
	// --listen order. Records of older daemons omit it; URL is then the only one.
	URLs  []string `json:"urls,omitempty"`
	Token string   `json:"token"`
	// Socket is the private Unix socket (mode 0600) local clients use with
	// Token. The TCP URL accepts only paired device credentials.
	Socket    string `json:"socket,omitempty"`
	AgentDir  string `json:"agentDir"`
	StartedAt int64  `json:"startedAt"` // Unix milliseconds
}

const (
	EndpointFile = "daemon.json"
	// TokenFile persists the generated private access token (mode 0600)
	// across daemon restarts; it is used only over the local socket.
	TokenFile = "token"
	// DaemonConfigFile is the optional daemon configuration in the state
	// directory for listeners, pairing links, backends, handoff and notifications.
	DaemonConfigFile = "mogud.json"
	EnvStateDir      = "MOGU_STATE_DIR"
	EnvURL           = "MOGU_URL"   // client: daemon WebSocket URL, overrides discovery
	EnvToken         = "MOGU_TOKEN" // client and daemon: access token
)
