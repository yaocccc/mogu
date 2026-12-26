import { ref, shallowReactive } from 'vue'
import { registerTestReset } from '@/lib/testReset'
import type { Image } from '@/protocol/types'
import { connection } from './connection'
import type { Tab } from './sessions'

export interface Attachment extends Image {
  id: string
  name: string
  /** Decoded size in bytes. */
  size: number
}

// Images survive closing or hiding a tab in this page. Nothing goes to disk.
export const memoryImages = shallowReactive(new Map<string, Attachment[]>())
function imageKey(kind: 'logical' | 'file' | 'draft' | 'creation' | 'handle', id: string) {
  return connection.url && JSON.stringify([connection.url, kind, id])
}
export function attachmentKey(tab: Tab) {
  if (tab.logicalId) return imageKey('logical', tab.logicalId)
  if (tab.file) return imageKey('file', tab.file)
  if (tab.session || tab.summary) return imageKey('handle', tab.id)
  return tab.creationId ? imageKey('creation', tab.creationId) : imageKey('draft', '')
}
export const draftImagesReset = ref(0)
export function hasDraftImages() {
  return memoryImages.has(imageKey('draft', ''))
}
export function clearDraftImages() {
  memoryImages.delete(imageKey('draft', ''))
  draftImagesReset.value++
}
export function hasCreationImages(id: string) {
  return memoryImages.has(imageKey('creation', id))
}
export function hasSessionImages(logicalId: string) {
  return memoryImages.has(imageKey('logical', logicalId))
}
export function forgetSessionImages(target: { logicalId?: string; file?: string }) {
  if (target.logicalId) memoryImages.delete(imageKey('logical', target.logicalId))
  if (target.file) memoryImages.delete(imageKey('file', target.file))
}

registerTestReset(() => {
  memoryImages.clear()
  draftImagesReset.value = 0
})
