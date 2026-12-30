import { computed, watch } from 'vue'
import { prefKey, usePref } from '@/stores/prefs'
import { readJSON, writeJSON } from '@/lib/storage'
import { browsing, pinned } from '@/stores/workspace'
import { connection } from '@/stores/connection'
import { RECENT_PREVIEW } from './history'

export const foldedSections = usePref('sidebar.folded', { recent: false, active: false }, v =>
  !!v && typeof v === 'object' && 'active' in v && typeof v.active === 'boolean' && 'recent' in v && typeof v.recent === 'boolean')

// Only remember geometry, never session names, paths or content.
const shapeKey = 'sidebar.skeleton'
const workspaceURL = computed(() => pinned.value?.url || connection.url)
interface Shape {
  active: number
}
function readShape(): Shape {
  const value = readJSON<Shape | null>(prefKey(shapeKey, 'daemon', workspaceURL.value), null)
  if (!value || !Number.isInteger(value.active) || value.active < 0 || value.active > 10) {
    return { active: 2 }
  }
  return { active: value.active }
}

export function rememberSidebarShape(activeCount: () => number) {
  watch([workspaceURL, (): Shape | null => {
    if (!browsing.value.loaded || !browsing.value.info || connection.state !== 'open') return null
    return { active: Math.min(10, activeCount()) }
  }], ([url, shape], [previousURL, previous]) => {
    if (!url || !shape || (url === previousURL && shape.active === previous?.active)) return
    writeJSON(prefKey(shapeKey, 'daemon', url), shape)
  }, { immediate: true })
}

export function skeletonSections() {
  const { active, recent } = foldedSections.value
  return [
    { kind: 'active', rows: active ? 0 : cachedActiveRows() },
    { kind: 'recent', rows: recent ? 0 : RECENT_PREVIEW + 1 },
  ] as const
}

export function cachedActiveRows() {
  return readShape().active
}
