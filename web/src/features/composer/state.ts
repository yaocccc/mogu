import { reactive, watch } from 'vue'
import { Methods } from '@/protocol/types'
import type { Command, ModelsPreviewResult } from '@/protocol/types'
import { call, connection, onReset } from '@/stores/connection'
import { sessions, tabMeta } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import type { Attachment } from './images'
import { isOnline } from './models'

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

export function openPanel(tab: Tab | null): void {
  if (!tab || tabMeta(tab)?.readOnly) return
  composer.panelTab = tab.id
}

export function closePanel(): void {
  composer.panelTab = ''
}

/** loadCommands fetches session.commands once per running session; never for a cold one. */
export async function loadCommands(tab: Tab | null): Promise<void> {
  const handle = tab?.session
  if (!tab || !handle || !isOnline(tab, tabMeta(tab)?.phase) || composer.commands[handle] || loading.has('c:' + handle)) return
  loading.add('c:' + handle)
  const gen = connection.generation
  try {
    const v = await call(Methods.SessionCommands, { session: handle })
    if (gen === connection.generation) composer.commands[handle] = v?.commands ?? []
  } catch {
    // An older Pi, or the session went away: no Pi commands in completion.
  } finally {
    loading.delete('c:' + handle)
  }
}

export function previewKey(tab: Tab | null): string {
  if (!tab) return ''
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
    const v = await call(Methods.ModelsPreview, tab.file ? { file: tab.file } : { cwd: tab.cwd })
    if (gen !== connection.generation) return null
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
  watch(() => connection.generation, drop)
  // Another daemon: previews by directory or file would describe the old one.
  onReset(drop)
  watch(
    () => sessions.tabs.map((t) => t.id).join(','),
    () => {
      const ids = new Set(sessions.tabs.map((t) => t.id))
      for (const id of Object.keys(composer.attachments)) if (!ids.has(id)) delete composer.attachments[id]
      if (composer.panelTab && !ids.has(composer.panelTab)) composer.panelTab = ''
    },
  )
}
