import { effectScope, markRaw, reactive, watch } from 'vue'
import { registerTestReset } from '@/lib/testReset'
import type { Command } from '@/protocol/types'
import { connection, onReset } from '@/stores/connection'
import { discoverCommands, getTab, isDraft, sessionAction, sessions, type Tab } from '@/stores/sessions'
import { attachmentKey, draftImagesReset, forgetSessionImages, memoryImages, type Attachment } from '@/stores/attachments'
import { returned } from '@/stores/queuedInput'
import { localId } from '@/lib/id'
import { nativeSpeeds, nextRoute, rememberSpeed } from '@/stores/routes'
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

const loading = new Set<string>()

export function attachmentsOf(id: string | undefined): Attachment[] {
  return (id && composer.attachments[id]) || []
}

export { attachmentKey, forgetSessionImages, loadPreview, previewKey, nextRoute }

export function updateImages(tab: Tab, list: Attachment[]) {
  const raw = list.map(a => markRaw(a))
  composer.attachments[tab.id] = raw
  const key = attachmentKey(tab)
  if (!key) return
  if (raw.length) memoryImages.set(key, raw)
  else memoryImages.delete(key)
}

export function nativeSpeedRow(tab: Tab | null, { route, speed } = nextRoute(tab)): FastRow | null {
  if (!tab || !route?.speeds?.length) return null
  const levels = ['auto', ...nativeSpeeds.filter(l => route.speeds?.includes(l))]
  return {
    value: speed ?? 'auto',
    levels,
    chooseNative(level) {
      if (tab.sending || !route.available || tab.snapshot?.meta?.readOnly || !levels.includes(level)) {
        toast('warning', t('Speed unavailable for this model', '当前模型不支持该速度档位'))
        return
      }
      rememberSpeed(route, level)

    },
  }
}

export function openPanel(tab: Tab | null): void {
  if (!tab || tab.snapshot?.meta?.readOnly) return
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
  if (!tab || !grant || composer.commands[grant.key] || loading.has(grant.key)) return
  loading.add(grant.key)
  try {
    const list = await discoverCommands(tab)
    if (list && sessionAction(tab, 'commands')?.key === grant.key) composer.commands[grant.key] = list
  } catch {
    // Discovery is optional; do not probe other methods or replay on reconnect.
  } finally {
    loading.delete(grant.key)
  }
}

let stopComposerWatches: (() => void) | undefined
let composerResetHooked = false

/** installComposerState drops per-connection caches and per-tab state of closed tabs. */
export function installComposerState(): void {
  if (stopComposerWatches) return
  const drop = () => {
    composer.commands = {}
    composer.panelTab = ''
  }
  if (!composerResetHooked) {
    composerResetHooked = true
    // Another daemon: its session handles and commands are not the old one's.
    onReset(drop)
  }
  const scope = effectScope(true)
  scope.run(() => {
    watch(() => sessions.tabs.map(t => sessionAction(t, 'commands')?.key ?? '').join('\0'), joined => {
      const existing = Object.keys(composer.commands)
      if (!existing.length) return
      const active = new Set(joined.split('\0').filter(Boolean))
      for (const key of existing) if (!active.has(key)) delete composer.commands[key]
    }, { flush: 'sync' })
    watch(() => connection.generation, drop)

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
    watch(draftImagesReset, () => {
      for (const tab of sessions.tabs) {
        if (isDraft(tab) && !tab.file && !tab.creationId) {
          delete composer.attachments[tab.id]
        }
      }
    }, { flush: 'sync' })
    watch(
      () => sessions.tabs.map((t) => t.id).join(','),
      () => {
        const ids = new Set(sessions.tabs.map((t) => t.id))
        for (const id of Object.keys(composer.attachments)) if (!ids.has(id)) delete composer.attachments[id]
        if (composer.panelTab && !ids.has(composer.panelTab)) composer.panelTab = ''
      },
    )
  })
  stopComposerWatches = () => scope.stop()
}

registerTestReset(() => {
  stopComposerWatches?.()
  stopComposerWatches = undefined
}, 'teardown')

registerTestReset(() => {
  composer.panelTab = ''
  composer.attachments = {}
  composer.commands = {}
  loading.clear()
})
