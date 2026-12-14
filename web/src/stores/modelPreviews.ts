import { ref } from 'vue'
import { Methods, type ModelsPreviewResult } from '@/protocol/types'
import { call, connection } from './connection'
import { daemon } from './daemon'
import type { Tab } from './sessions'

export const routed = () => daemon.info?.features?.includes('modelRoutesV1') === true

export function bindingKey(tab: Tab | null) {
  return [connection.generation, tab?.session, tab?.snapshot?.meta.bindingEpoch ?? 0].join(':')
}

// The composer and submit path share the same binding-scoped catalog. A
// submit racing the first preview can join it without another model query.
export const previews = ref<Record<string, ModelsPreviewResult>>({})
const loading = new Map<string, Promise<ModelsPreviewResult | null>>()

export function previewKey(tab: Tab | null): string {
  if (!tab) return ''
  if (routed()) return bindingKey(tab) + ':' + (tab.logicalId || tab.cwd)
  return tab.file ? 'file:' + tab.file : 'cwd:' + tab.cwd
}

export function pendingPreview(tab: Tab) {
  return loading.get(previewKey(tab))
}

export async function loadPreview(tab: Tab | null, force = false): Promise<ModelsPreviewResult | null> {
  const key = previewKey(tab)
  if (!tab || !key || key === 'cwd:') return null
  if (!force && previews.value[key]) return previews.value[key]
  const pending = loading.get(key)
  if (pending) return pending
  const gen = connection.generation
  const request = routed() && tab.session && tab.phase === 'ready'
    ? call(Methods.SessionModels, { session: tab.session }).then(m => ({ current: m.current, models: m.models ?? [], thinking: '', routes: m.routes }))
    : call(Methods.ModelsPreview, tab.file && !routed() ? { file: tab.file } : { cwd: tab.cwd })
  const result = request.then(v => {
    if (gen !== connection.generation || key !== previewKey(tab)) return null
    previews.value[key] = v
    return v
  }).catch(() => null).finally(() => loading.delete(key))
  loading.set(key, result)
  return result
}
