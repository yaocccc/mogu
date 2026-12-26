import { markRaw, reactive, ref, shallowReactive } from 'vue'
import type { Image } from '@/protocol/types'
import { localId } from '@/lib/id'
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
export const editorImages = reactive<Record<string, Attachment[]>>({})

export function updateImages(tab: Tab, list: (Image | Attachment)[]) {
  const raw = list.map((image): Attachment => {
    if ('id' in image) return markRaw(image)
    return markRaw({ ...image, id: localId('img'), name: 'image', size: Math.floor(image.data.replace(/=+$/, '').length * 3/4) })
  })
  editorImages[tab.id] = raw
  const key = attachmentKey(tab)
  if (!key) return
  if (raw.length) memoryImages.set(key, raw)
  else memoryImages.delete(key)
}

function imageKey(kind: 'logical' | 'file' | 'draft' | 'handle', id: string) {
  return connection.url && JSON.stringify([connection.url, kind, id])
}
export function attachmentKey(tab: Tab) {
  if (tab.logicalId) return imageKey('logical', tab.logicalId)
  if (tab.file) return imageKey('file', tab.file)
  // While session.new is pending, a different draft may take the New slot.
  if (tab.session || tab.summary || tab.isolated || tab.sending) return imageKey('handle', tab.id)
  return imageKey('draft', '')
}
// Restore an invalidated session's attachments under a private draft key
// before the composer's synchronous new-tab watcher runs.
export function moveToDraft(tab: Tab, id: string): boolean {
  const key = attachmentKey(tab)
  const images = memoryImages.get(key)
  if (!images) return false
  memoryImages.delete(key)
  memoryImages.set(imageKey('handle', id), images)
  return true
}
export const draftImagesReset = ref(0)
export function hasDraftImages() {
  return memoryImages.has(imageKey('draft', ''))
}
export function clearDraftImages() {
  memoryImages.delete(imageKey('draft', ''))
  draftImagesReset.value++
}
export function forgetSessionImages(target: { logicalId?: string; file?: string }) {
  if (target.logicalId) memoryImages.delete(imageKey('logical', target.logicalId))
  if (target.file) memoryImages.delete(imageKey('file', target.file))
}
