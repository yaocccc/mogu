import { reactive, watch } from 'vue'
import { Methods } from '@/protocol/types'
import type { Command, ModelsPreviewResult } from '@/protocol/types'
import { call, connection, onReset } from '@/stores/connection'
import { sessions, tabMeta } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import type { Attachment } from './images'
import { returned } from '@/stores/queuedInput'
import { localId } from '@/lib/id'
import { bindingKey, historyRoute, initialRoute, routed } from '@/stores/routes'
import { codexFastLevels, isOnline, type FastRow } from './models'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'

/** Shared state of the composer feature (one page). */
export const composer = reactive({
  /** Tab whose model panel is open, or "". */
  panelTab: '',
  /** Bumped to move focus into the input (e.g. after session.editor). */
  focus: 0,
  /** Image attachments per tab id (kept until a send succeeds). */
  attachments: {} as Record<string, Attachment[]>,
  /** session.commands per session handle (running sessions only). */
  commands: {} as Record<string, Command[]>,
  /** models.preview by "file:<path>" or "cwd:<dir>". */
  previews: {} as Record<string, ModelsPreviewResult>,
})

const loading = new Set<string>()

export function attachmentsOf(id: string | undefined): Attachment[] {
  return (id && composer.attachments[id]) || []
}

function imageKey(kind: 'logical' | 'file' | 'draft', id: string) {
  return connection.url && JSON.stringify([connection.url, kind, id])
}
export function attachmentKey(tab: Tab) {
  return tab.logicalId ? imageKey('logical', tab.logicalId) : tab.file ? imageKey('file', tab.file) : imageKey('draft', tab.creationId || tab.cwd)
}
const memoryImages = new Map<string, Attachment[]>()
// A closed (including hidden) tab can still own images in this page.
export function forgetSessionImages(target: { logicalId?: string; file?: string }) {
  if (target.logicalId) memoryImages.delete(imageKey('logical', target.logicalId))
  if (target.file) memoryImages.delete(imageKey('file', target.file))
}
export function updateImages(tab: Tab, list: Attachment[]) {
  composer.attachments[tab.id] = list
  const key = attachmentKey(tab)
  if (!key) return
  if (list.length) memoryImages.set(key, list)
  else memoryImages.delete(key)
}
export function selectedModelRoute(tab: Tab | null) {
  if (!tab) return
  const catalog = composer.previews[previewKey(tab)]
  if (!catalog) return
  const meta = tabMeta(tab)
  if (tab.session && meta && !meta.selectedRoute) return historyRoute(meta, catalog.routes)
  const id = meta?.selectedRoute || tab.staged.routeId
  return catalog.routes?.find(r => r.routeId === id) ?? (!tab.session && !tab.logicalId ? initialRoute(catalog, tab) : undefined)
}

export function nativeSpeedRow(tab: Tab | null): FastRow | null {
  const route = selectedModelRoute(tab)
  if (!tab || !route?.speeds?.length) return null
  const levels = ['auto', ...codexFastLevels.filter(l => route.speeds?.includes(l))]
  return {
    value: tab.speed?.routeId === route.routeId ? tab.speed.level : 'auto',
    levels,
    chooseNative(level) {
      if (tab.sending || !route.available || tabMeta(tab)?.readOnly || !levels.includes(level)) {
        toast('warning', t('Speed unavailable for this model', '当前模型不支持该速度档位'))
        return
      }
      tab.speed = level === 'auto' ? undefined : { routeId: route.routeId, level }
    },
  }
}

export function openPanel(tab: Tab | null): void {
  if (!tab || tabMeta(tab)?.readOnly) return
  composer.panelTab = tab.id
  if (routed() && connection.state === 'open') void loadPreview(tab, true)
}

export function closePanel(): void {
  composer.panelTab = ''
}

/** loadCommands fetches session.commands once per running session; never for a cold one. */
export async function loadCommands(tab: Tab | null): Promise<void> {
  const handle = tab?.session
  const epoch = bindingKey(tab)
  if (!tab || !handle || !isOnline(tab, tabMeta(tab)?.phase) || composer.commands[handle] || loading.has('c:' + epoch)) return
  loading.add('c:' + epoch)
  const gen = connection.generation
  try {
    const v = await call(Methods.SessionCommands, { session: handle })
    if (gen === connection.generation && bindingKey(tab) === epoch) composer.commands[handle] = v?.commands ?? []
  } catch {
    // An older Pi, or the session went away: no Pi commands in completion.
  } finally {
    loading.delete('c:' + epoch)
  }
}

export function previewKey(tab: Tab | null): string {
  if (!tab) return ''
  if (routed()) return bindingKey(tab) + ':' + (tab.logicalId || tab.cwd)
  return tab.file ? 'file:' + tab.file : 'cwd:' + tab.cwd
}

/** loadPreview fetches models.preview for a draft (by cwd) or a saved session (by file). */
export async function loadPreview(tab: Tab | null, force = false): Promise<ModelsPreviewResult | null> {
  const key = previewKey(tab)
  if (!tab || !key || key === 'cwd:') return null
  if (!force && composer.previews[key]) return composer.previews[key]
  if (loading.has(key)) return null
  loading.add(key)
  const gen = connection.generation
  try {
    const v = routed() && tab.session && tab.phase === 'ready'
      ? await call(Methods.SessionModels, { session: tab.session }).then(m => ({ current: m.current, models: m.models ?? [], thinking: '', routes: m.routes }))
      : await call(Methods.ModelsPreview, tab.file && !routed() ? { file: tab.file } : { cwd: tab.cwd })
    if (gen !== connection.generation || key !== previewKey(tab)) return null
    composer.previews[key] = v
    return v
  } catch {
    return null
  } finally {
    loading.delete(key)
  }
}

let installed = false

/** installComposerState drops per-connection caches and per-tab state of closed tabs. */
export function installComposerState(): void {
  if (installed) return
  installed = true
  const drop = () => {
    composer.commands = {}
    composer.previews = {}
    composer.panelTab = ''
  }
  watch(() => sessions.tabs.map(t => [t.session, t.snapshot?.meta.bindingEpoch] as const), (list, old) => {
    for (const [session, epoch] of list) if (old?.some(([s,e]) => s === session && e !== epoch)) delete composer.commands[session]
  }, { flush: 'sync' })
  watch(() => connection.generation, drop)
  // Another daemon: previews by directory or file would describe the old one.
  onReset(drop)
  watch(returned, () => {
    for (const [id, images] of Object.entries(returned)) {
      const tab = sessions.tabs.find(t => t.id === id)
      if (tab && images.length) updateImages(tab, [...attachmentsOf(id), ...images.map(i => ({...i, id:localId('img'), name:'image', size:Math.floor(i.data.replace(/=+$/, '').length * 3/4)}))])
      delete returned[id]
    }
  })
  watch(() => sessions.tabs.map(tab => [tab.id, attachmentKey(tab)] as const), (rows, prev) => {
    for (const [id,key] of rows) {
      const old = prev?.find(([pid]) => pid === id)?.[1]
      if (!key || old === key) continue
      const before = composer.attachments[id]
      if (old && before?.length) {
        memoryImages.delete(old)
        memoryImages.set(key,before)
      } else if (memoryImages.has(key)) composer.attachments[id] = memoryImages.get(key)!
    }
  })
  watch(
    () => sessions.tabs.map((t) => t.id).join(','),
    () => {
      const ids = new Set(sessions.tabs.map((t) => t.id))
      for (const id of Object.keys(composer.attachments)) if (!ids.has(id)) delete composer.attachments[id]
      if (composer.panelTab && !ids.has(composer.panelTab)) composer.panelTab = ''
    },
  )
}
