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
export const memoryImages = new Map<string, Attachment[]>()
function imageKey(kind: 'logical' | 'file' | 'draft', id: string) {
  return connection.url && JSON.stringify([connection.url, kind, id])
}
export function attachmentKey(tab: Tab) {
  if (tab.logicalId) return imageKey('logical', tab.logicalId)
  return tab.file ? imageKey('file', tab.file) : imageKey('draft', tab.creationId || tab.cwd)
}
export function forgetSessionImages(target: { logicalId?: string; file?: string }) {
  if (target.logicalId) memoryImages.delete(imageKey('logical', target.logicalId))
  if (target.file) memoryImages.delete(imageKey('file', target.file))
}
