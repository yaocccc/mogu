// Wire types of the Mogu protocol.
// Generated interfaces and constants live in ./types.generated.ts (regenerate
// with `go generate ./internal/proto`; enforced by internal/proto/gen_ts_test.go).
// This file adds typed RPC request/response/event payload maps.

export * from './types.generated'

import type {
  Accounts,
  BackendSetToolDisabledParams,
  BackendSetToolHookParams,
  BackendTools,
  ClientFeatures,
  CommandsPreviewParams,
  CommandsResult,
  CompactParams,
  DaemonInfo,
  WebBundle,
  WebBundleParams,
  DelegateList,
  DelegatesUpdateParams,
  DialogResponse,
  DirsParams,
  DirsResult,
  EditorText,
  FSDirsParams,
  FSDirsResult,
  FSFilesParams,
  FSFilesResult,
  FSGitParams,
  FSGitResult,
  FSPreviewParams,
  FSPreviewResult,
  LogicalRef,
  Method,
  Methods,
  ModelsPreviewParams,
  ModelsPreviewResult,
  ModelsResult,
  Notify,
  OperationRef,
  OperationStatus,
  Patch,
  PluginCommands,
  PluginList,
  PluginReloadParams,
  PluginRunParams,
  PluginRunResult,
  PluginsChanged,
  PluginSetEnabledParams,
  ProjectAddParams,
  ProjectPinParams,
  ProjectRef,
  ProjectRenameParams,
  ProjectsResult,
  ReloadResult,
  SessionAbortResult,
  SessionClosed,
  SessionCloseParams,
  SessionForked,
  SessionForkParams,
  SessionHandoffParams,
  SessionHandoffResult,
  SessionHistoryPage,
  SessionHistoryParams,
  SessionItemChunk,
  SessionItemChunkParams,
  SessionNewParams,
  SessionOpened,
  SessionOpenParams,
  SessionRef,
  SessionsDeleteParams,
  SessionsDeletePreviewResult,
  SessionsDeleteResult,
  SessionsListParams,
  SessionsListResult,
  SessionsLive,
  SessionsRenameParams,
  SessionSummaryParams,
  SessionSummaryResult,
  Snapshot,
  SubmitParams,
  ToolViewParams,
  ToolViewResult,
  UsageFooter,
  UsagePlans,
  UsageSetEnabledParams,
  UsageSetSourceParams,
  UsageSettings,
  Worktree,
  WorktreeCreateParams,
  WorktreesListParams,
  WorktreesListResult,
} from './types.generated'

/** Each method pairs its parameters with its optional result type.
 * Use undefined for a method that takes no parameters. */
interface Calls {
  [Methods.ClientEnableFeatures]: [ClientFeatures, ClientFeatures]
  [Methods.SessionsHide]: [LogicalRef]
  [Methods.SessionsRestore]: [LogicalRef]
  [Methods.DaemonInfo]: [undefined, DaemonInfo]
  [Methods.DaemonWebBundle]: [WebBundleParams, WebBundle]
  [Methods.PluginsRun]: [PluginRunParams, PluginRunResult]
  [Methods.PluginsList]: [undefined, PluginList]
  [Methods.PluginsReload]: [PluginReloadParams, PluginList]
  [Methods.PluginsSetEnabled]: [PluginSetEnabledParams, PluginList]

  [Methods.DaemonReload]: [undefined, ReloadResult]
  [Methods.DaemonShutdown]: [undefined]
  [Methods.SessionsLive]: [undefined, SessionsLive]
  [Methods.SessionsList]: [SessionsListParams, SessionsListResult]
  [Methods.SessionsDirs]: [DirsParams, DirsResult]
  [Methods.SessionsRename]: [SessionsRenameParams]
  [Methods.SessionsDelete]: [SessionsDeleteParams, SessionsDeleteResult | undefined]
  [Methods.SessionsDeletePreview]: [SessionsDeleteParams, SessionsDeletePreviewResult]
  [Methods.ProjectsList]: [undefined, ProjectsResult]
  [Methods.ProjectsAdd]: [ProjectAddParams, ProjectsResult]
  [Methods.ProjectsUse]: [ProjectRef, ProjectsResult]
  [Methods.ProjectsRename]: [ProjectRenameParams, ProjectsResult]
  [Methods.ProjectsPin]: [ProjectPinParams, ProjectsResult]
  [Methods.ProjectsDelete]: [ProjectRef, ProjectsResult]
  [Methods.WorktreesList]: [WorktreesListParams, WorktreesListResult]
  [Methods.WorktreesCreate]: [WorktreeCreateParams, Worktree]
  [Methods.ModelsPreview]: [ModelsPreviewParams, ModelsPreviewResult]
  [Methods.CommandsPreview]: [CommandsPreviewParams, CommandsResult]
  [Methods.DelegatesList]: [undefined, DelegateList]
  [Methods.DelegatesUpdate]: [DelegatesUpdateParams, DelegateList]
  [Methods.BackendTools]: [undefined, BackendTools]
  [Methods.BackendSetToolDisabled]: [BackendSetToolDisabledParams, BackendTools]
  [Methods.BackendSetToolHook]: [BackendSetToolHookParams, BackendTools]
  [Methods.UsageSettings]: [undefined, UsageSettings]
  [Methods.UsageSetEnabled]: [UsageSetEnabledParams, UsageSettings]
  [Methods.UsageSetSource]: [UsageSetSourceParams, UsageSettings]
  [Methods.UsagePlans]: [undefined, UsagePlans]
  [Methods.UsageUnsubscribe]: [undefined]
  [Methods.AccountsList]: [undefined, Accounts]
  [Methods.AccountsUnsubscribe]: [undefined]
  [Methods.FSDirs]: [FSDirsParams, FSDirsResult]
  [Methods.FSFiles]: [FSFilesParams, FSFilesResult]
  // Accepts absolute or cwd-relative paths; the result is cwd-relative and may start with ../.
  [Methods.FSPreview]: [FSPreviewParams, FSPreviewResult]
  [Methods.FSGit]: [FSGitParams, FSGitResult]
  [Methods.SessionNew]: [SessionNewParams, SessionOpened]
  [Methods.SessionOpen]: [SessionOpenParams, SessionOpened]
  [Methods.SessionClose]: [SessionCloseParams]
  [Methods.SessionSubscribe]: [SessionRef, Snapshot]
  [Methods.SessionSummary]: [SessionSummaryParams, SessionSummaryResult]
  [Methods.SessionHistory]: [SessionHistoryParams, SessionHistoryPage]
  // An item with deferredBytes may carry a text preview. Read the original from offset zero.
  [Methods.SessionItemChunk]: [SessionItemChunkParams, SessionItemChunk]
  [Methods.SessionUnsubscribe]: [SessionRef]
  [Methods.SessionSubmit]: [SubmitParams, OperationStatus]
  [Methods.SessionHandoff]: [SessionHandoffParams, SessionHandoffResult]
  [Methods.OperationsGet]: [OperationRef, OperationStatus]
  [Methods.OperationsAcknowledge]: [OperationRef, OperationStatus]

  [Methods.SessionAbort]: [SessionRef, SessionAbortResult]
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
  'usage.footerChanged': UsageFooter
  'delegates.changed': Record<string, never>
  'backend.toolsChanged': Record<string, never>
  /** Invalidate usage.settings on all authenticated connections. */
  'usage.settingsChanged': Record<string, never>
  'accounts.changed': Accounts
  'plugins.commandsChanged': PluginCommands

  'plugins.changed': PluginsChanged
  'plugins.summaryChanged': Record<string, never>
  'sessions.changed': Record<string, never>
  'session.operationChanged': OperationStatus
  'session.patch': Patch
  'session.notify': Notify
  'session.editor': EditorText
  'session.closed': SessionClosed
}
