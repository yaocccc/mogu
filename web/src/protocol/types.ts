// Wire types of the Mogu protocol, written by hand from
// internal/proto/proto.go and internal/view/*.go (the source of truth).
// tests/contract.test.ts reads those Go files and fails when a method,
// event, error code or JSON field exists there but not here, when an
// interface here has a field that its Go struct lacks, or when a field's
// type or optionality here differs from its Go definition.
//
// Field names are the JSON wire names. Optional (`?`) marks fields the
// daemon omits when empty (`omitempty`); clients must also ignore fields and
// events they do not know.

/** Raw JSON forwarded unchanged (Go json.RawMessage). */
export type JSONValue = unknown

export const PROTOCOL_VERSION = 7
export const DEFAULT_LISTEN = '127.0.0.1:8765'
export const WS_PATH = '/ws'
export const HEALTH_PATH = '/healthz'


export const Methods = {
  ClientEnableFeatures: 'client.enableFeatures',
  SessionsHide: 'sessions.hide',
  SessionsRestore: 'sessions.restore',
  DaemonInfo: 'daemon.info',
  PluginsRun: 'plugins.run',
  PluginsAct: 'plugins.act',
  PluginsList: 'plugins.list',
  PluginsReload: 'plugins.reload',
  PluginsSetEnabled: 'plugins.setEnabled',

  DaemonReload: 'daemon.reload',
  DaemonShutdown: 'daemon.shutdown',

  SessionsLive: 'sessions.live',
  SessionsList: 'sessions.list',
  SessionsDirs: 'sessions.dirs',
  SessionsRename: 'sessions.rename',
  SessionsDelete: 'sessions.delete',

  ProjectsList: 'projects.list',
  ProjectsAdd: 'projects.add',
  ProjectsUse: 'projects.use',
  ProjectsRename: 'projects.rename',
  ProjectsPin: 'projects.pin',
  ProjectsDelete: 'projects.delete',
  WorktreesList: 'worktrees.list',
  WorktreesCreate: 'worktrees.create',

  ModelsPreview: 'models.preview',
  BackendTools: 'backend.tools',
  BackendSetToolDisabled: 'backend.setToolDisabled',
  UsageSettings: 'usage.settings',
  UsageSetEnabled: 'usage.setEnabled',
  UsageSetSource: 'usage.setSource',
  UsagePlans: 'usage.plans',
  UsageUnsubscribe: 'usage.unsubscribe',
  AccountsList: 'accounts.list',
  AccountsUnsubscribe: 'accounts.unsubscribe',
  DashboardSubscribe: 'dashboard.subscribe',
  DashboardUnsubscribe: 'dashboard.unsubscribe',
  SpeedList: 'speed.list',
  SpeedSet: 'speed.set',

  FSDirs: 'fs.dirs',
  FSFiles: 'fs.files',
  FSPreview: 'fs.preview',
  FSGit: 'fs.git',

  SessionNew: 'session.new',
  SessionOpen: 'session.open',
  SessionClose: 'session.close',
  SessionSubscribe: 'session.subscribe',
  SessionSummary: 'session.summary',
  SessionHistory: 'session.history',
  SessionItemChunk: 'session.itemChunk',
  SessionUnsubscribe: 'session.unsubscribe',

  SessionSelectRoute: 'session.selectRoute',
  SessionSubmit: 'session.submit',
  SessionHandoff: 'session.handoff',
  SessionCancelPending: 'session.cancelPending',
  SessionResumePending: 'session.resumePending',
  OperationsGet: 'operations.get',
  OperationsAcknowledge: 'operations.acknowledge',

  SessionAbort: 'session.abort',
  SessionDequeue: 'session.dequeue',
  SessionCompact: 'session.compact',
  SessionModels: 'session.models',

  SessionCommands: 'session.commands',
  SessionDialog: 'session.dialog',
  SessionToolView: 'session.toolView',
  SessionFork: 'session.fork',
} as const
export type Method = (typeof Methods)[keyof typeof Methods]

export const Events = {
  SessionsLive: 'sessions.live',
  ProjectsChanged: 'projects.changed',
  UsageChanged: 'usage.changed',
  BackendToolsChanged: 'backend.toolsChanged',
  UsageSettingsChanged: 'usage.settingsChanged',
  AccountsChanged: 'accounts.changed',
  SpeedChanged: 'speed.changed',
  DashboardChanged: 'dashboard.changed',
  PluginCommandsChanged: 'plugins.commandsChanged',
  PluginSidebarChanged: 'plugins.sidebarChanged',

  PluginsChanged: 'plugins.changed',
  PluginsSummaryChanged: 'plugins.summaryChanged',
  SessionsChanged: 'sessions.changed',
  SessionOperationChanged: 'session.operationChanged',
  SessionPatch: 'session.patch',
  SessionNotify: 'session.notify',
  SessionEditor: 'session.editor',
  SessionClosed: 'session.closed',
} as const
export type EventName = (typeof Events)[keyof typeof Events]

export const Codes = {
  BadRequest: 'bad_request',
  UnknownMethod: 'unknown_method',
  NotFound: 'not_found',
  Busy: 'busy',
  Conflict: 'conflict',
  ReadOnly: 'read_only',
  Backend: 'backend',
  /** The outcome is unknown (timeout, EOF, lost connection): never retry automatically. */
  Unknown: 'unknown',
  Internal: 'internal',
  Unavailable: 'unavailable',
} as const
export type Code = (typeof Codes)[keyof typeof Codes]

export const Phases = {
  Cold: 'cold',
  Starting: 'starting',
  Live: 'live',
  Stopping: 'stopping',
  Failed: 'failed',
} as const
export type Phase = (typeof Phases)[keyof typeof Phases]

export const Statuses = {
  Idle: 'idle',
  Working: 'working',
  Waiting: 'waiting',
  Error: 'error',
} as const
export type Status = (typeof Statuses)[keyof typeof Statuses]


/** Error.reason values of session.fork (code `unavailable`). */
export const ForkReasons = {
  BusyTurn: 'fork_busy_turn',
  IncompleteReply: 'fork_incomplete_reply',
  Changed: 'fork_changed',
  NoTurn: 'fork_no_turn',
  Failed: 'fork_failed',
} as const

/** Error.reason values of cross-instance rejection and session.handoff (code `unavailable`). */
export const HandoffReasons = {
  Required: 'handoff_required',
  Unsupported: 'handoff_unsupported',
  TargetUnavailable: 'handoff_target_unavailable',
  Busy: 'handoff_busy',
  Empty: 'handoff_empty',
  Unverified: 'handoff_unverified',
  Budget: 'handoff_budget',
  CredentialMaterial: 'handoff_credential_material',
  UnextractableText: 'handoff_unextractable_text',
} as const

/** Known session.notify codes (internal/view/notice.go). */
export const NoticeCodes = {
  Autonamed: 'autoname.renamed',
  Redacted: 'filter.redacted',
  ContextReady: 'context.ready',
  ContextApplied: 'context.applied',
  ContextFailed: 'context.failed',
  WorkerSettingsSaved: 'worker.settings-saved',
  WorkerSettingsError: 'worker.settings-error',
  TierSettingsSaved: 'tier.settings-saved',
  TierInvalidLevel: 'tier.settings-invalid-level',
  TierSettingsError: 'tier.settings-error',
} as const

// ---- frames ----

export interface Frame {
  id?: number
  method?: string
  params?: JSONValue
  result?: JSONValue
  error?: Error
  event?: string
  data?: JSONValue
}

/** Wire error object (named after Go proto.Error). */
export interface Error {
  code: string
  message: string
  reason?: string
}

// ---- daemon ----

export interface ClientFeatures {
  features: string[]
}

export interface ScanStatus {
  instance: string
  state: string
  scanning: boolean
  complete: boolean
}

export interface LogicalRef {
  logicalId: string
}

export interface PluginBinding {
  command: string
  /** Opaque generation ID. */
  id: string
}

export interface PluginCommands {
  bindings?: Record<string, PluginBinding>
  commands: string[]
}

/** Static presentation metadata, including currently empty registrations. */
export interface PluginWidget {
  kind: 'card' | 'meter' | 'sidebar' | 'summary'
  id: string
  title: string
  titleZh?: string
  emptyText?: string
  countRows?: boolean
}

export interface PluginsChanged {
  /** If present replaces the whole registration list. An empty list clears it. */
  widgets?: PluginWidget[]
}

/** plugins.sidebarChanged: a full replacement; [] clears the items, an absent footer clears the footer. */
export interface PluginSidebar {
  items: PluginCard[]
  footer?: PluginFooter
}

/** Optional inline styling. Text concatenates to the plain-text fallback. */
export interface PluginSpan {
  text: string
  tone?: 'default' | 'muted' | 'dim' | 'accent' | 'success' | 'warning' | 'danger'
  bold?: boolean
  italic?: boolean
  underline?: boolean
  strike?: boolean
  code?: boolean
}

/** the built-in quota footer's meters and hover detail. */
export interface PluginFooter {
  variant?: 'compact' | 'minimal'
  popover?: 'hover' | 'click' | 'none'
  title: string
  /** Overrides title for Chinese clients when present. */
  titleZh?: string
  meters: PluginMeter[]
  /** Text rows shown only in the hover/tap detail, after the meters. */
  details?: PluginFooterDetail[]
}

/** One detail-only row in a meter popover. Spans apply to the value. */
export interface PluginFooterDetail {
  spans?: PluginSpan[]
  label: string
  /** Display text, for example "42%" or "12.5". */
  value: string
  /** '' (neutral), 'warning' or 'danger'. */
  tone?: string
  /** Optional countdown target, Unix ms on the daemon's clock. */
  resetAt?: number
}

export interface PluginMeter {
  label: string
  short?: string
  /** 0–100. */
  percent: number
  /** '' (neutral), 'warning' or 'danger'. */
  tone?: string
  /** Optional countdown target, Unix ms on the daemon's clock. */
  resetAt?: number
}


export interface PluginRunParams {
  /** Echo PluginBinding.id only for host activation. */
  binding?: string
  name: string
  args?: string
  session?: string
  bindingEpoch?: number
}

export interface PluginActParams {
  cardId: string
  actionId: string
}

export interface PluginRunResult {
  open?: PluginView
  notify?: string
  editor?: string
}

/** one discovered or configured plugin; name is display-only. */
export interface PluginInfo {
  id: string
  name: string
  description: string
  descriptionZh?: string
  enabled: boolean
  active: boolean
  available: boolean

  version?: string
  activeVersion?: string
  toolViews?: string[]
  sourceChanged?: boolean
  configChanged?: boolean
  loadError?: string
}

export interface PluginReloadParams {
  id: string
}

/** plugins.list, plugins.reload and every plugins.set* reply. */
export interface PluginList {
  plugins: PluginInfo[]
}

export interface PluginSetEnabledParams {
  id: string
  enabled: boolean
}


/** daemon.reload: active plugin IDs and one safe diagnostic per failed plugin. */
export interface ReloadResult {
  plugins: string[]
  errors: string[]
}

export interface DaemonInfo {
  features: string[]
  pluginCommands?: string[]
  pluginBindings?: Record<string, PluginBinding>
  pluginWidgets?: PluginWidget[]
  /** daemon-wide plain-text sidebar items, sorted by id. */
  pluginSidebar?: PluginCard[]
  /** the built-in quota footer; absent = none. */
  pluginFooter?: PluginFooter
  version: string
  buildRevision?: string
  protocol: number
  pid: number
  hostname: string
  home: string
  agentDir: string
  defaultCwd: string
  startedAt: number
  now: number
}

export interface SessionIdentity {
  nativeDelete?: boolean
  deleteAll?: string
  selectedRoute?: string
  selectionVersion?: number
  logicalId?: string
  parentLogicalId?: string
  source?: string
  availability?: string
  nativeId: string
  file: string
  cwd: string
  projectCwd?: string
  modified: number
}

export interface SessionHandle {
  session: string
}

export interface SessionInfo extends SessionIdentity, SessionHandle {
  hidden?: boolean
  selectedThinking?: string
  activeRoute?: string
  bindingEpoch?: number
  name: string
  title: string
  phase: Phase
  status: Status
  error?: string
  readOnly?: boolean
  /** Daemon-clock Unix ms when the current active run started; absent when idle. */
  workingStartedAt?: number
}

export interface QueuedPreview {
  text?: string
  imageCount?: number
}

/** Read-only backend stream. */
export interface ExtensionView {
  key: string
  renderer: string
  revision: number
  data: JSONValue
}

export interface SessionActions {
  fork?: boolean
  handoff?: boolean
  compact?: boolean
  compactInstructions?: boolean
  commands?: boolean
  dequeue?: boolean
}

export interface ActionTarget {
  bindingEpoch: number
  phase: Phase
  selectionVersion: number
}

export interface SessionMeta extends SessionInfo {
  actions?: SessionActions
  switchState?: string
  intents?: string[]
  pendingOperations?: OperationStatus[]
  queuedPreviews?: Record<string, QueuedPreview>
  queuePaused?: boolean
  busy: boolean
  compacting: boolean
  model: ModelInfo
  thinking: string
  speed?: string
  stats: Stats
  steering?: string[]
  followUp?: string[]
  working: Working
  dialogs?: Dialog[]
  statuses?: Record<string, string>
  widgets?: Widget[]

  extensions?: ExtensionView[]
  git?: GitStatus
  messageCount: number
}

export interface QuestionAnswer {
  choices?: string[]
  custom?: string[]
}

export interface Question {
  question: string
  label?: string
  options?: string[]
  multiSelect?: boolean
  answer?: QuestionAnswer
}

export interface Questionnaire {
  questions: Question[]
  active: number
  problem?: string
  submit?: string
}

export interface Dialog {
  trustDirectory?: string
  bindingEpoch?: number
  id: string
  method: 'select' | 'confirm' | 'input' | 'editor' | string
  title?: string
  message?: string
  options?: string[]
  questionnaire?: Questionnaire
  placeholder?: string
  prefill?: string
  timeoutMs?: number
  created: number
  raw?: JSONValue
}

export interface Widget {
  key: string
  lines: string[]
  placement?: 'aboveEditor' | 'belowEditor' | string
}

export interface SessionRef extends SessionHandle {
  target?: ActionTarget
  maxBytes?: number // subscribe only
  lazyToolDetails?: boolean // window subscriptions only
  toolDisplay?: boolean // subscribe only
  bindingEpoch?: number // abort only: observed writer generation
  operation?: string // abort only: observed running operation
}

export interface SessionSummaryParams extends SessionHandle {
  bindingEpoch: number
}

export interface SessionSummaryResult {
  revision: number
  cards: PluginCard[]
}

export interface SessionHistoryParams extends SessionHandle {
  before: number
  revision: number
  maxBytes?: number
}

export interface SessionHistoryPage {
  revision: number
  itemBase: number
  items: Item[]
}

export interface SessionItemChunkParams extends SessionHandle {
  index: number
  revision: number
  offset: number
}

export interface SessionItemChunk {
  revision: number
  data: string // base64 of original item JSON bytes
  next: number
  done: boolean
}

export interface SessionsLive {
  sessions: SessionInfo[]
}

export interface SessionsListParams {
  indexed?: boolean
  query?: string
  source?: string
  logicalIds?: string[]
  hidden?: boolean
  cursor?: string
  refresh?: boolean
  cwd?: string
  projectCwd?: string
  limit?: number
}

export interface UsagePlans {
  plans: PlanQuota[]
}

export interface BackendTools {
  instances: BackendToolSettings[]
}

export interface BackendToolSettings {
  instanceId: string
  label: string
  tools: string[]
  customNames: boolean
  disabledTools: string[]
}

export interface BackendSetToolDisabledParams {
  instanceId: string
  tool: string
  disabled: boolean
}

export interface UsageSettings {
  available: boolean
  /** Saved preference, independent of availability. */
  enabled: boolean
  sources: UsageSource[]
}

export interface UsageSource {
  instanceId: string
  provider: string
  item: string
  label: string
  enabled: boolean
}

export interface UsageSetEnabledParams {
  enabled: boolean
}

export interface UsageSetSourceParams {
  instanceId: string
  provider: string
  item: string
  enabled: boolean
}

/** Public login metadata per backend instance; never credentials or account IDs. */
export interface Account {
  instanceId: string
  driver: string
  provider: string
  type: string
  username?: string
}

export interface Accounts {
  accounts: Account[]
}

export interface Worktree {
  cwd: string
  branch?: string
  head?: string
}

export interface WorktreesListParams {
  cwd: string
}

export interface WorktreesListResult {
  worktrees: Worktree[]
  defaultDir?: string
}

export interface WorktreeCreateParams {
  cwd: string
  name: string
  base?: string
  branch?: string
  path?: string
}

export interface Project extends ProjectRef {
  pinned?: boolean
  lastUsed?: number
}

export interface ProjectsResult {
  projects: Project[]
}

export interface ProjectAddParams {
  name: string
  cwd: string
}

export interface ProjectRef {
  name: string
  cwd: string
}

export interface ProjectRenameParams extends ProjectRef {
  newName: string
}

export interface ProjectPinParams extends ProjectRef {
  pinned: boolean
}

export interface ModelsPreviewParams {
  cwd?: string
  file?: string
}

export interface ModelPreview extends ModelInfo {
  levels?: string[]
}

export interface ModelRoute {
  speeds?: string[]
  sharedSpeed?: boolean
  routeId: string
  backendId: string
  backendName: string
  provider: string
  model: string
  name: string
  available: boolean
  images: boolean
  reason?: string
  thinking?: string[]
}
export interface SelectionResult {
  selectionVersion: number
}
export interface OperationRef {
  operationId: string
  session?: string
}
export interface OperationStatus {
  seq?: number
  intent?: string
  nativeReceipt?: string
  selectionVersion?: number
  operationId: string
  logicalId: string
  state: string
  routeId?: string
  thinking?: string
  reason?: string
}
export interface SessionHandoffParams extends SessionHandle {
  targetBackend: string
  target?: ActionTarget
}
export interface SessionHandoffResult {
  targetBackend: string
  cwd: string
  projectCwd?: string
  text: string
}
export interface SelectRouteParams extends SessionHandle {
  routeId: string
  expectedSelectionVersion: number
  thinking?: string
}
export interface SubmitParams extends SelectRouteParams {
  localRoute?: boolean
  handoff?: boolean
  speed?: string
  operationId: string
  intent: 'next' | 'steer' | 'followUp'
  text: string
  images?: Image[]
}
export interface ModelsPreviewResult {
  defaultRoute?: string
  routes?: ModelRoute[]
  current: ModelInfo
  thinking: string
  models: ModelPreview[]
  available?: ModelPreview[]
}

export interface SessionSummary extends SessionIdentity {
  name?: string
  firstMessage?: string
  parentFile?: string
  session?: string
  status?: Status
}

export interface SessionsListResult {
  total?: number
  titlesPending?: boolean
  next?: string
  discovery?: ScanStatus[]
  sessions: SessionSummary[]
}

export interface DirsParams {
  limit?: number
}

export interface DirsResult {
  discovery?: ScanStatus[]
  dirs: string[]
}

export interface SessionsRenameParams extends SessionOpenParams {
  name: string
}

export interface SessionsDeleteParams extends SessionOpenParams {
  /** Instead of logicalId, require that this logical session is still archived. */
  archivedId?: string
  deleteAll?: string
  force?: boolean
}

export interface FSDirsParams {
  path: string
}

export interface FSDirsResult {
  dir: string
  entries: string[]
  exists: boolean
}

/** a subscribed session's file, including epoch zero. */
export interface FSPreviewParams extends SessionHandle {
  bindingEpoch: number
  path: string
}

export interface FSPreviewResult {
  /** Normalized path relative to the session cwd. */
  path: string
  mimeType: string
  /** Standard base64. */
  data: string
}

export interface FSGitParams {
  withLines?: boolean
  cwd: string
}

export interface FSGitResult {
  git?: GitStatus
}

/**
 * fs.files searches a session's cwd, or `cwd` when `session` is empty (a
 * client draft; absolute or "~", empty = DaemonInfo.defaultCwd). Older
 * daemons ignore `cwd` and fail without a session.
 */
export interface FSFilesParams extends SessionHandle {
  cwd?: string
  query: string
  limit?: number
  /** Case-insensitive in-order subsequence match ("gitn" finds ".gitignore"), file names first. Omitted: substring match. */
  fuzzy?: boolean
}

export interface FSFilesResult {
  files: string[]
  /** Echoed when the daemon honored a fuzzy request. */
  fuzzy?: boolean
}

export interface SessionNewParams {
  creationId: string
  routeId: string
  cwd: string
  projectCwd?: string
  thinking?: string
}

export interface SessionOpenParams {
  logicalId?: string
  file?: string
}

export interface SessionOpened {
  session: SessionInfo
}

export interface SessionCloseParams extends SessionHandle {
  force?: boolean
  bindingEpoch?: number // forced close only
}

export interface Snapshot {
  /** First loaded absolute item index. */
  itemBase?: number
  revision: number
  meta: SessionMeta
  items: Item[]
}

export interface Patch extends SessionHandle {
  windowReset?: boolean
  revision: number
  meta?: SessionMeta
  items?: ItemsPatch
  deltas?: ItemDelta[]
}

export interface ItemsPatch {
  start: number
  items: Item[] | null
}

export interface ItemDelta {
  index: number
  id: string
  text?: string
  thinking?: string
}


export interface DequeueResult {
  steering?: string[]
  followUp?: string[]
}

export interface CompactParams extends SessionHandle {
  target?: ActionTarget
  instructions?: string
}

export interface SpeedState {
  backendId: string
  level: string
  revision: number
}

export interface SpeedSetParams {
  backendId: string
  level: string
}

export interface ModelsResult {
  routes?: ModelRoute[]
  scoped?: ModelInfo[]
  models: ModelInfo[]
  current: ModelInfo
}

export interface ToolViewParams extends SessionHandle {
  bindingEpoch: number
  item: string
  target: string
}

export interface ToolViewResult {
  open: PluginView
}

export interface SessionForkParams extends SessionHandle {
  target?: ActionTarget
  entry: string
}

export interface SessionForked {
  logicalId?: string
  parentLogicalId?: string
  file: string
  nativeId: string
  name: string
  cwd: string
  parentFile: string
  turn: number
}


export interface Command {
  name: string
  description?: string
  source?: 'extension' | 'prompt' | 'skill' | string
}

export interface CommandsResult {
  commands: Command[]
}

export interface DialogResponse extends SessionHandle {
  trustDirectory?: boolean

  bindingEpoch?: number
  dialog: string
  value?: string
  answer?: QuestionAnswer
  page?: number
  confirmed?: boolean
  cancelled?: boolean
}

export interface Notify extends SessionHandle {
  level: 'info' | 'warning' | 'error' | string
  message: string
  code?: string
  params?: NoticeParams
}

export interface EditorText extends SessionHandle {
  text: string
}

export interface SessionClosed extends SessionHandle {
  reason?: string
}

/** Discovery record of a local daemon (daemon.json). Browsers cannot read it. */
export interface Endpoint {
  pid: number
  /** First loopback listen address, else the first one (display). */
  url: string
  /** Every TCP listen address (loopback or private IPv4) in listen order. */
  urls?: string[]
  token: string
  /** Private Unix socket for local clients (never used by the browser). */
  socket?: string
  agentDir: string
  startedAt: number
}

// ---- view: display data ----

export interface ModelInfo {
  id: string
  name?: string
  provider?: string
  contextWindow?: number
}

export interface TokenCounts {
  input: number
  output: number
  cacheRead: number
  cacheWrite: number
}

export interface Stats extends TokenCounts {
  userMessages: number
  assistantMessages: number
  toolResults: number
  toolCalls: number
  totalMessages: number
  total: number
  cost: number
  hasCost: boolean
  contextTokens?: number
  contextPercent?: number
  contextWindow: number
}

export interface Image {
  data: string
  mimeType: string
}

export interface CompactionMetrics {
  beforeTokens: number
  afterTokens: number
}

export interface GitStatus {
  branch: string
  staged?: number
  modified?: number
  untracked?: number
  conflicts?: number
  truncated?: boolean
  changedFiles?: number
  addedLines?: number
  deletedLines?: number
  linesKnown?: boolean
}

export interface PlanQuota {
  instanceId?: string
  provider?: string
  item?: string
  label: string
  short?: string
  remainingPercent?: number
  resetAt?: number
  /** Length of the quota window in minutes (10080 = weekly); absent when unknown. */
  windowMinutes?: number
  credits?: number
  unlimitedCredits?: boolean
}


export interface Working {
  active: boolean
  present: boolean
  /** RFC 3339 time (Go time.Time). */
  started: string
  ended: string
  turn: number
  input: number
  output: number
}

/** Resolved by the daemon; clients never evaluate declarations or data paths. */
export interface ToolDisplay {
  plugin: string
  /** Use the native tool inspector. */
  genericDetail?: boolean
  expanded?: boolean
  title?: PluginSpan[]
  badge?: PluginSpan[]
  timer?: DisplayTimer
  blocks?: DisplayBlock[]
  detail?: DisplayBlock[]
}

export interface DisplayBlock {
  kind: 'line' | 'field' | 'heading' | 'text' | 'markdown' | 'code' | 'output' | 'list' | 'section' | 'meter' | 'table' | 'tabs' | 'button'
  key?: string
  tone?: string
  /** Meter value, 0–100. */
  percent?: number
  /** Unix milliseconds on the daemon's clock. */
  resetAt?: number
  table?: string[][]
  tabs?: DisplayTab[]
  action?: DisplayAction
  label?: string
  text?: string
  spans?: PluginSpan[]
  rows?: DisplayRow[]
  blocks?: DisplayBlock[]
  collapsed?: boolean
  omitted?: number
}

export interface DisplayTab {
  key: string
  title: string
  blocks: DisplayBlock[]
}

export interface DisplayAction {
  /** Opaque ID from the published snapshot. */
  id: string
  /** Accessible name, including for icon-only buttons. */
  label: string
  icon?: string
}

export interface PluginView {
  container: 'modal' | 'inspector'
  title: string
  blocks: DisplayBlock[]
}

export interface DisplayRow {
  key?: string
  checked?: boolean
  action?: DisplayAction
  /** Secondary actions. */
  actions?: DisplayAction[]
  /** Show the title and hint on one line; expand the row's blocks on demand. */
  collapsed?: boolean
  spans?: PluginSpan[]
  meta?: PluginSpan[]
  /** Short leading status glyph. */
  marker?: PluginSpan[]
  /** Plain-text name of marker for tooltips and screen readers; only with marker. */
  markerLabel?: string
  /** Secondary text; omitted when blank. */
  hint?: PluginSpan[]
  timer?: DisplayTimer
  blocks?: DisplayBlock[]
}

export interface DisplayTimer {
  startedAt: number
  finishedAt?: number
}

/**
 * One display block of a transcript. IDs stay stable while text streams, so
 * renderers may key caches and folds by ID. Clients must render unknown roles
 * with a generic fallback.
 */
export interface Item {
  display?: ToolDisplay
  source?: string
  deferredBytes?: number
  toolSummary?: boolean // explicit itemChunk read, never an automatic deferred load
  toolHint?: string
  id: string
  role: 'user' | 'assistant' | 'thinking' | 'tool' | 'bash' | 'compaction' | 'custom' | string
  text?: string
  thinking?: string
  toolId?: string
  toolName?: string
  arguments?: JSONValue
  details?: JSONValue
  images?: Image[]
  estimatedTokens?: number
  compaction?: CompactionMetrics
  messageIndex?: number
  running?: boolean
  error?: boolean
  hasResult?: boolean
}

export interface DashboardSubscribeParams {
  passive?: boolean
}

export interface PluginCard {
  blocks?: DisplayBlock[]
  spans?: PluginSpan[]
  id: string
  title: string
  text: string
}

/** Dashboard meter group: built-in "quota" first if present, then plugins by ID. */
export interface PluginMeterCard {
  variant?: 'bars' | 'compact'
  popover?: 'hover' | 'click' | 'none'
  details?: PluginFooterDetail[]
  id: string
  title: string
  titleZh?: string
  meters: PluginMeter[]
}

export interface Dashboard {
  revision: number
  window?: ActivityWindow
  pluginCards?: PluginCard[]
  pluginMeters?: PluginMeterCard[]
  loading?: boolean
  failed?: boolean
  stale?: boolean
}

export interface ActivityWindow {
  start: string
  todayIndex: number
  counts: number[]
  asOf: number
  zone: string
  stats?: DashboardStats
}

export interface DashboardStats extends TokenCounts {
  activityTotals?: ActivityTotals
  byWeeks?: ActivityTotals[]
  todaySessions: number
  todayTurns: number
  todayProjects: number
  todayTools: number
  models?: ActivityCount[]
  projects?: ActivityCount[]
  usageRecorded: boolean
  tokenKnown: number
  cacheHit?: number
}

export interface ActivityTotals {
  sessions: number
  projects: number
}

export interface ActivityCount {
  name: string
  count: number
}

export interface NoticeParams {
  name?: string
  path?: string
  reason?: string
  message?: string
  level?: string
  contextTokens?: number
  durationMs?: number
  generationMs?: number
  beforeTokens?: number
  afterTokens?: number
}

/** Each method pairs its parameters with its optional result type.
 * Use undefined for a method that takes no parameters. */
interface Calls {
  [Methods.ClientEnableFeatures]: [ClientFeatures, ClientFeatures]
  [Methods.SessionsHide]: [LogicalRef]
  [Methods.SessionsRestore]: [LogicalRef]
  [Methods.DaemonInfo]: [undefined, DaemonInfo]
  [Methods.PluginsRun]: [PluginRunParams, PluginRunResult]
  [Methods.PluginsAct]: [PluginActParams, PluginRunResult]
  [Methods.PluginsList]: [undefined, PluginList]
  [Methods.PluginsReload]: [PluginReloadParams, PluginList]
  [Methods.PluginsSetEnabled]: [PluginSetEnabledParams, PluginList]

  [Methods.DaemonReload]: [undefined, ReloadResult]
  [Methods.DaemonShutdown]: [undefined]
  [Methods.SessionsLive]: [undefined, SessionsLive]
  [Methods.SessionsList]: [SessionsListParams, SessionsListResult]
  [Methods.SessionsDirs]: [DirsParams, DirsResult]
  [Methods.SessionsRename]: [SessionsRenameParams]
  [Methods.SessionsDelete]: [SessionsDeleteParams]
  [Methods.ProjectsList]: [undefined, ProjectsResult]
  [Methods.ProjectsAdd]: [ProjectAddParams, ProjectsResult]
  [Methods.ProjectsUse]: [ProjectRef, ProjectsResult]
  [Methods.ProjectsRename]: [ProjectRenameParams, ProjectsResult]
  [Methods.ProjectsPin]: [ProjectPinParams, ProjectsResult]
  [Methods.ProjectsDelete]: [ProjectRef, ProjectsResult]
  [Methods.WorktreesList]: [WorktreesListParams, WorktreesListResult]
  [Methods.WorktreesCreate]: [WorktreeCreateParams, Worktree]
  [Methods.ModelsPreview]: [ModelsPreviewParams, ModelsPreviewResult]
  [Methods.BackendTools]: [undefined, BackendTools]
  [Methods.BackendSetToolDisabled]: [BackendSetToolDisabledParams, BackendTools]
  [Methods.UsageSettings]: [undefined, UsageSettings]
  [Methods.UsageSetEnabled]: [UsageSetEnabledParams, UsageSettings]
  [Methods.UsageSetSource]: [UsageSetSourceParams, UsageSettings]
  [Methods.UsagePlans]: [undefined, UsagePlans]
  [Methods.UsageUnsubscribe]: [undefined]
  [Methods.AccountsList]: [undefined, Accounts]
  [Methods.AccountsUnsubscribe]: [undefined]
  [Methods.DashboardSubscribe]: [DashboardSubscribeParams | undefined, Dashboard]
  [Methods.DashboardUnsubscribe]: [undefined]
  [Methods.SpeedList]: [undefined, SpeedState[]]
  [Methods.SpeedSet]: [SpeedSetParams, SpeedState]
  [Methods.FSDirs]: [FSDirsParams, FSDirsResult]
  [Methods.FSFiles]: [FSFilesParams, FSFilesResult]
  [Methods.FSPreview]: [FSPreviewParams, FSPreviewResult]
  [Methods.FSGit]: [FSGitParams, FSGitResult]
  [Methods.SessionNew]: [SessionNewParams, SessionOpened]
  [Methods.SessionOpen]: [SessionOpenParams, SessionOpened]
  [Methods.SessionClose]: [SessionCloseParams]
  [Methods.SessionSubscribe]: [SessionRef, Snapshot]
  [Methods.SessionSummary]: [SessionSummaryParams, SessionSummaryResult]
  [Methods.SessionHistory]: [SessionHistoryParams, SessionHistoryPage]
  [Methods.SessionItemChunk]: [SessionItemChunkParams, SessionItemChunk]
  [Methods.SessionUnsubscribe]: [SessionRef]
  [Methods.SessionSelectRoute]: [SelectRouteParams, SelectionResult]
  [Methods.SessionSubmit]: [SubmitParams, OperationStatus]
  [Methods.SessionHandoff]: [SessionHandoffParams, SessionHandoffResult]
  [Methods.SessionCancelPending]: [SessionRef & { operationId: string }, OperationStatus]
  [Methods.SessionResumePending]: [SessionRef]
  [Methods.OperationsGet]: [OperationRef, OperationStatus]
  [Methods.OperationsAcknowledge]: [OperationRef, OperationStatus]

  [Methods.SessionAbort]: [SessionRef]
  [Methods.SessionDequeue]: [SessionRef, DequeueResult]
  [Methods.SessionCompact]: [CompactParams]
  [Methods.SessionModels]: [SessionRef, ModelsResult]

  [Methods.SessionCommands]: [SessionRef, CommandsResult]
  [Methods.SessionDialog]: [DialogResponse]
  [Methods.SessionToolView]: [ToolViewParams, ToolViewResult]
  [Methods.SessionFork]: [SessionForkParams, SessionForked]
}

export type MethodParams = { [M in Method]: Calls[M][0] }
export type MethodResults = {
  [M in Method as Calls[M]['length'] extends 2 ? M : never]: Calls[M][1]
}

/** Typed payloads of events. */
export interface EventPayloads {
  'sessions.live': SessionsLive
  'projects.changed': ProjectsResult
  'usage.changed': UsagePlans
  'backend.toolsChanged': Record<string, never>
  /** Invalidate usage.settings on all authenticated connections. */
  'usage.settingsChanged': Record<string, never>
  'accounts.changed': Accounts
  'speed.changed': SpeedState
  'dashboard.changed': Dashboard
  'plugins.commandsChanged': PluginCommands
  'plugins.sidebarChanged': PluginSidebar

  'plugins.changed': PluginsChanged
  'plugins.summaryChanged': Record<string, never>
  'sessions.changed': Record<string, never>
  'session.operationChanged': OperationStatus
  'session.patch': Patch
  'session.notify': Notify
  'session.editor': EditorText
  'session.closed': SessionClosed
}
