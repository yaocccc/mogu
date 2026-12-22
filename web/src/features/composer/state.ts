import { reactive, watch } from 'vue'
import { once } from '@/lib/once'
import type { Command } from '@/protocol/types'
import { connection, onReset } from '@/stores/connection'
import { discoverCommands, getTab, sessionAction, sessions, tabMeta, type Tab } from '@/stores/sessions'
import { attachmentKey, forgetSessionImages, memoryImages, type Attachment } from '@/stores/attachments'
import { returned } from '@/stores/queuedInput'
import { localId } from '@/lib/id'
import { historyRoute, initialRoute, nativeSpeeds, nextRoute, preferredSpeed, rememberSpeed } from '@/stores/routes'
import { loadPreview, previewKey, previews } from '@/stores/modelPreviews'
import type { FastRow } from './models'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'

/** Shared state of the composer feature (one page). */
export const composer = reactive({
  /** Tab whose model panel is open, or "". */
  panelTab: '',
  /** Image attachments per tab id (kept until a send succeeds). */
  attachments: {} as Record<string, Attachment[]>,
  /** Only the current live owner's explicit discovery result. */
  commands: {} as Record<string, Command[]>,
  previews,
})

const loading = new Map<string, Promise<void>>()

export function attachmentsOf(id: string | undefined): Attachment[] {
  return (id && composer.attachments[id]) || []
}

export { attachmentKey, forgetSessionImages, loadPreview, previewKey }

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
  const id = nextRoute(tab).routeId
  if (tab.session && meta && !id) return historyRoute(meta, catalog.routes)
  return catalog.routes?.find(r => r.routeId === id) ?? (!tab.session && !tab.logicalId ? initialRoute(catalog, tab) : undefined)
}

export function nativeSpeedRow(tab: Tab | null, route = selectedModelRoute(tab)): FastRow | null {
  if (!tab || route?.sharedSpeed || !route?.speeds?.length) return null
  const levels = ['auto', ...nativeSpeeds.filter(l => route.speeds?.includes(l))]
  return {
    value: preferredSpeed(route) ?? 'auto',
    levels,
    chooseNative(level) {
      if (tab.sending || !route.available || tabMeta(tab)?.readOnly || !levels.includes(level)) {
        toast('warning', t('Speed unavailable for this model', '当前模型不支持该速度档位'))
        return
      }
      rememberSpeed(route, level)

    },
  }
}

export function openPanel(tab: Tab | null): void {
  if (!tab || tabMeta(tab)?.readOnly) return
  composer.panelTab = tab.id
}

export function closePanel(): void {
  composer.panelTab = ''
}

export function ownerCommands(tab: Tab | null): Command[] {
  const key = sessionAction(tab, 'commands')?.key
  return key ? composer.commands[key] ?? [] : []
}

export async function loadCommands(tab: Tab | null): Promise<void> {
  const grant = sessionAction(tab, 'commands')
  if (!tab || !grant || composer.commands[grant.key]) return
  const pending = loading.get(grant.key)
  if (pending) return pending
  const request = discoverCommands(tab).then(list => {
    if (list && sessionAction(tab, 'commands')?.key === grant.key) composer.commands[grant.key] = list
  }).catch(() => {
    // Discovery is optional; do not probe other methods or replay on reconnect.
  }).finally(() => loading.delete(grant.key))
  loading.set(grant.key, request)
  return request
}

/** installComposerState drops per-connection caches and per-tab state of closed tabs. */
export const installComposerState = once(() => {
  const drop = () => {
    composer.commands = {}
    composer.panelTab = ''
  }
  watch(() => sessions.tabs.map(t => sessionAction(t, 'commands')?.key), keys => {
    for (const key of Object.keys(composer.commands)) if (!keys.includes(key)) delete composer.commands[key]
  }, { flush: 'sync' })
  watch(() => connection.generation, drop)

  // Another daemon: its session handles and commands are not the old one's.
  onReset(drop)
  watch(returned, () => {
    for (const [id, images] of Object.entries(returned)) {
      const tab = getTab(id)
      if (tab && images.length) updateImages(tab, [...attachmentsOf(id), ...images.map(i => ({...i, id:localId('img'), name:'image', size:Math.floor(i.data.replace(/=+$/, '').length * 3/4)}))])
      delete returned[id]
    }
  })
  // Move images before a new draft can claim the old key, even in the same tick.
  watch(() => sessions.tabs.map(tab => [tab.id, attachmentKey(tab)] as const), (rows, prev) => {
    const previous = new Map(prev)
    for (const [id, key] of rows) {
      const old = previous.get(id)
      if (!key || old === key) continue
      const before = composer.attachments[id]
      if (old && before?.length) {
        memoryImages.delete(old)
        memoryImages.set(key, before)
      } else if (memoryImages.has(key)) composer.attachments[id] = memoryImages.get(key)!
    }
  }, { immediate: true, flush: 'sync' })
  watch(
    () => sessions.tabs.map((t) => t.id).join(','),
    () => {
      const ids = new Set(sessions.tabs.map((t) => t.id))
      for (const id of Object.keys(composer.attachments)) if (!ids.has(id)) delete composer.attachments[id]
      if (composer.panelTab && !ids.has(composer.panelTab)) composer.panelTab = ''
    },
  )
})
