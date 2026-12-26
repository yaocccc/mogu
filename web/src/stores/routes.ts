import { reactive } from 'vue'
import { readJSON, storageKey, writeJSON } from '@/lib/storage'
import { prefKey } from './prefs'
import type { ModelRoute, ModelsPreviewResult, OperationStatus, SessionMeta } from '@/protocol/types'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { previewKey, previews } from './modelPreviews'
import type { Tab } from './sessions'

export { bindingKey } from './modelPreviews'

// Render protocol labels as inert single-line text. Never transform the
// opaque IDs used for RPCs or the original submitted message.
export const routeLabel = oneLine

export const noUsableModels = () => t('No usable models', '没有可用模型')
export const checkModelHost = () => t(
  'Run mogud doctor on the daemon host and check the configured backends.',
  '请在 daemon 主机上运行 mogud doctor，并检查后端配置。',
)
export const chooseModel = () => t('Choose a model in /model before sending.', '发送前请在 /model 中选择模型。')

/** Deduplicates backend IDs while preserving order, appending "(id)" when two backends share a label. */
export function disambiguateLabels(entries: Iterable<[string, string | undefined]>): Map<string, string> {
  const names = new Map<string, string>()
  for (const [id, raw] of entries) {
    if (!id) continue
    const label = oneLine(raw) || oneLine(id)
    if (!names.has(id) || (raw && names.get(id) === oneLine(id))) names.set(id, label)
  }
  const seen = new Set<string>(), duplicates = new Set<string>()
  for (const label of names.values()) {
    if (seen.has(label)) duplicates.add(label)
    seen.add(label)
  }
  for (const [id, label] of names) {
    if (duplicates.has(label)) names.set(id, `${label} (${oneLine(id)})`)
  }
  return names
}

// An active send belongs to the running turn. Staged model, effort and speed
// still describe the next start; don't change them when sending mid-turn.
export function submissionRoute(tab: Tab | null) {
  const meta = tab?.snapshot?.meta
  if (!tab?.session || !meta?.busy || !meta.activeRoute) return { ...nextRoute(tab), active: false }
  const catalog = previews.value[previewKey(tab)]
  const route = sessionRoutes(tab, catalog?.routes).find(r => r.routeId === meta.activeRoute)
  return { catalog, route, routeId: meta.activeRoute, thinking: meta.activeThinking, speed: undefined, active: true }
}

export function nextRoute(tab: Tab | null) {
  const meta = tab?.snapshot?.meta
  const catalog = tab ? previews.value[previewKey(tab)] : undefined
  const list = sessionRoutes(tab, catalog?.routes)
  const staged = tab?.staged.routeId ? tab.staged : undefined
  const id = staged?.routeId || meta?.activeRoute
  const route = id ? list.find(r => r.routeId === id)
    : tab?.session && meta ? historyRoute(meta, list)
    : tab && !tab.session && !tab.logicalId && catalog ? initialRoute(catalog, tab) : undefined
  // Live thinking describes the model, not the accepted turn's request.
  let thinking = staged ? staged.thinking : id ? meta?.activeThinking : meta?.thinking
  if (route && (!tab?.session || (route.available && staged?.thinking))) {
    thinking = preferredThinking(route, tab?.staged.thinking)
  }
  return { catalog, route, routeId: id || route?.routeId, thinking, speed: route && preferredSpeed(route) }
}

export const identity = (s: { logicalId?: string; file?: string }) => s.logicalId ? 'logical:' + s.logicalId : ''
export function newOperationId() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('')
}
// localStorage is shared by other open browser tabs. Only the tab which
// submitted the operation may follow a handoff, including after reload.
const ownerKey = storageKey('routeOwner')
export const routeOwner = readJSON<string>(ownerKey, '', 'session') || newOperationId()
writeJSON(ownerKey, routeOwner, 'session')

export function matchesSession(op: OperationStatus, id: string) {
  return op.logicalId === id
}
export function sessionBackend(tab: Tab | null | undefined) {
  if (!tab || (!tab.session && !tab.logicalId)) return
  const source = tab.snapshot?.meta.source
  return source && source !== 'mixed' ? source : undefined
}
/** Restricts routes on an existing session to its owning backend instance. */
export function sessionRoutes(tab: Tab | null | undefined, routes?: ModelRoute[]): ModelRoute[] {
  const list = routes ?? []
  const source = sessionBackend(tab)
  return source ? list.filter(r => r.backendId === source) : list
}
// Keep open drafts in sync even if browser storage is unavailable.
const lastRoutes = reactive(new Map<string, string>())

export function initialRoute(
  catalog: ModelsPreviewResult,
  tab: Pick<Tab, 'staged'> & Partial<Pick<Tab, 'handoffBackend'>>,
): ModelRoute | undefined {
  const routes = catalog.routes?.filter(r => r.available && (!tab.handoffBackend || r.backendId === tab.handoffBackend))
  if (!routes?.length) return
  if (tab.staged.routeId) return routes.find(r => r.routeId === tab.staged.routeId)
  const key = prefKey('lastRoute', 'daemon')
  const saved = lastRoutes.get(key) ?? readJSON<string>(key, '')
  return routes.find(r => r.routeId === saved) ?? routes[0]
}
// History can identify a route only on its exact native instance.
export function historyRoute(meta: SessionMeta, routes?: ModelRoute[]) {
  const model = meta.model
  if (!meta.source || meta.source === 'mixed' || !model?.id || !model.provider) return
  const matches = routes?.filter(r => r.available && r.backendId === meta.source &&
    r.provider === model.provider && r.model === model.id && (!meta.thinking || r.thinking?.includes(meta.thinking)))
  return matches?.length === 1 ? matches[0] : undefined
}

// The same model can be served by multiple instances with different levels.
function routePrefKey(name: 'routeThinking' | 'routeSpeed', route: ModelRoute) {
  return prefKey(name + ':' + JSON.stringify([route.backendId, route.provider, route.model]), 'daemon')
}

const thinkingChoices = reactive(new Map<string, string>())
export function preferredThinking(route: ModelRoute, current?: string) {
  const levels = route.thinking
  if (!levels?.length) return ''
  if (current && levels.includes(current)) return current
  const key = routePrefKey('routeThinking', route)
  const saved = thinkingChoices.get(key) ?? readJSON<string>(key, '')
  return [saved, 'high', 'medium', 'xhigh'].find(level => level && levels.includes(level)) || ''
}

// Native speeds are per-turn overrides, not part of a draft or a receipt.
// A known tier must also be advertised by the current route.
export const nativeSpeeds = ['normal', 'fast', 'ultrafast']
const speedChoices = reactive(new Map<string, string>())
export function preferredSpeed(route: ModelRoute) {
  if (!route.speeds?.length) return
  const key = routePrefKey('routeSpeed', route)
  const level = speedChoices.get(key) ?? readJSON<string>(key, '')
  return nativeSpeeds.includes(level) && route.speeds.includes(level) ? level : undefined
}

export function rememberSpeed(route: ModelRoute, level: string) {
  if (level !== 'auto' && (!nativeSpeeds.includes(level) || !route.speeds?.includes(level))) return
  const key = routePrefKey('routeSpeed', route)
  writeJSON(key, level === 'auto' ? undefined : level)
  speedChoices.set(key, level === 'auto' ? '' : level)
}

// Confirming a model (even the current one) sets the preference. Adjusting
// effort alone only stages settings for this tab.
export function chooseRoute(tab: Tab, route: ModelRoute, thinking = '') {
  if (!stageRoute(tab, route, thinking)) return false
  const key = prefKey('lastRoute', 'daemon')
  writeJSON(key, route.routeId)
  lastRoutes.set(key, route.routeId)
  return true
}

export function stageRoute(tab: Tab, route: ModelRoute, thinking: string) {
  if ((!tab.session && tab.sending) || !route.available || (thinking && !route.thinking?.includes(thinking))) return false
  const key = thinking && routePrefKey('routeThinking', route)
  thinking ||= preferredThinking(route)
  const meta = tab.snapshot?.meta
  if (identity(tab) || tab.session) {
    if (!tab.session || tab.phase !== 'ready' || !meta || meta.readOnly || !meta.logicalId) return false
    if (meta.source && meta.source !== 'mixed' && route.backendId !== meta.source) return false
  }
  tab.staged = { routeId: route.routeId, thinking }
  if (!tab.session && !tab.logicalId && tab.handoffBackend) {
    tab.handoffBackend = route.backendId
  }
  if (key) {
    writeJSON(key, thinking)
    thinkingChoices.set(key, thinking)
  }
  return true
}
export function canAcknowledge(s: OperationStatus) {
  return s.state === 'unknown' || s.state === 'create_unknown' || (s.state === 'accepted' && s.reason === 'terminal_unknown')
}
export function uncertain(s: OperationStatus) {
  if (s.state === 'acknowledged') return false
  return ['unknown','send_attempting','creating','create_unknown','terminal_unknown'].includes(s.state) || s.reason === 'terminal_unknown'
}
export function terminal(s: OperationStatus) {
  return ['bound','not_written','discarded_empty','completed','failed','acknowledged','interrupted_unsent'].includes(s.state)
}

// Never roll back a final or natively accepted state.
export function advances(old: OperationStatus | undefined, op: OperationStatus) {
  if (!old) return true
  if (old.seq && op.seq && old.seq !== op.seq) return op.seq > old.seq
  if (terminal(old)) return false
  if (terminal(op)) return true
  if (old.state === op.state) return old.reason !== 'terminal_unknown' || op.reason === 'terminal_unknown'
  switch (old.state) {
    case 'creating': return op.state === 'create_unknown'
    case 'send_attempting': return op.state === 'unknown' || op.state === 'accepted'
    case 'unknown': return op.state === 'accepted'
    default: return false
  }
}
