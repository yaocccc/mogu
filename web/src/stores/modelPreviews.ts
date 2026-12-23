import { ref } from 'vue'
import { Methods, type ModelsPreviewResult } from '@/protocol/types'
import { call, connection, onReady, onReset } from './connection'
import type { Tab } from './sessions'


export function bindingKey(tab: Tab | null) {
  return [connection.generation, tab?.session, tab?.snapshot?.meta.bindingEpoch ?? 0].join(':')
}

// The composer and submit path share the same binding-scoped catalog. A
// submit racing the first preview can join it without another model query.
export const previews = ref<Record<string, ModelsPreviewResult>>({})
const loading = new Map<string, Promise<ModelsPreviewResult | null>>()
// Keys carry the connection generation, so earlier entries are unreachable.
const evict = () => { previews.value = {} }
onReady(evict)
onReset(evict)

export function previewKey(tab: Tab | null): string {
  // Do not cache a project preview under the session's binding while its
  // subscription is being refreshed (the handle and epoch can be reused).
  if (!tab || (tab.phase !== 'ready' && tab.phase !== 'draft')) return ''
  return bindingKey(tab) + ':' + (tab.logicalId || tab.cwd)
}

export function pendingPreview(tab: Tab) {
  return loading.get(previewKey(tab))
}

const MAX_PREVIEW_CACHE = 64

export async function loadPreview(tab: Tab | null, force = false): Promise<ModelsPreviewResult | null> {
  const key = previewKey(tab)
  if (!tab || !key) return null
  if (!force && previews.value[key]) return previews.value[key]
  const pending = loading.get(key)
  if (pending) return pending
  const request = tab.session && tab.phase === 'ready'
    ? call(Methods.SessionModels, { session: tab.session }).then(m => ({ current: m.current, models: m.models ?? [], thinking: '', routes: m.routes }))
    : call(Methods.ModelsPreview, { cwd: tab.cwd })
  const result = request.then(v => {
    if (key !== previewKey(tab)) return null
    const map = previews.value
    if (!(key in map)) {
      const keys = Object.keys(map)
      if (keys.length >= MAX_PREVIEW_CACHE) delete map[keys[0]]
    }
    map[key] = v
    return v
  }).catch(() => null).finally(() => loading.delete(key))
  loading.set(key, result)
  return result
}
