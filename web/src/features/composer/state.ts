import { reactive, watch, watchSyncEffect } from 'vue'
import { once } from '@/lib/once'
import type { Command } from '@/protocol/types'
import { connection, onReset } from '@/stores/connection'
import { discoverCommands, isDraft, sessionAction, sessions, type Tab } from '@/stores/sessions'
import { attachmentKey, draftImagesReset, editorImages, forgetSessionImages, memoryImages, updateImages, type Attachment } from '@/stores/attachments'
import { nativeSpeeds, nextRoute, rememberSpeed } from '@/stores/routes'
import { loadPreview, previewKey, previews } from '@/stores/modelPreviews'
import type { FastRow } from './models'
import { toast } from '@/stores/ui'
import { t } from '@/lib/i18n'

/** Shared state of the composer feature (one page). */
export const composer = reactive({
  /** Tab whose model panel is open, or "". */
  panelTab: '',
  attachments: editorImages,
  /** Only the current live owner's explicit discovery result. */
  commands: {} as Record<string, Command[]>,
  previews,
})

const loading = new Set<string>()

export function attachmentsOf(id: string | undefined): Attachment[] {
  return (id && composer.attachments[id]) || []
}

export { attachmentKey, forgetSessionImages, loadPreview, previewKey, nextRoute, updateImages }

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

/** installComposerState drops per-connection caches and per-tab state of closed tabs. */
export const installComposerState = once(() => {
  const drop = () => {
    composer.commands = {}
    composer.panelTab = ''
  }
  // Track tab snapshots only until all cached command grants are accounted for.
  watchSyncEffect(() => {
    const stale = new Set(Object.keys(composer.commands))
    if (!stale.size) return
    for (const tab of sessions.tabs) {
      const grant = sessionAction(tab, 'commands')
      if (grant) stale.delete(grant.key)
      if (!stale.size) return
    }
    for (const key of stale) delete composer.commands[key]
  })
  watch(() => connection.generation, drop)

  // Another daemon: its session handles and commands are not the old one's.
  onReset(drop)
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
      if (isDraft(tab) && !tab.file && !tab.isolated) {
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
