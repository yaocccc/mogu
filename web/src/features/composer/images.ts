import type { Image } from '@/protocol/types'
import { localId } from '@/lib/id'

/** Image attachments of a prompt: PNG, JPEG, GIF or WebP, 8 MiB in total. */
export const IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'] as const
export const MAX_IMAGE_BYTES = 8 * 1024 * 1024

// Do not open the legacy database to inspect its contents or wait for other
// tabs to release it. New attachments never leave memory for local storage.
export function discardLegacyImageDatabase(): void {
  try {
    const request = globalThis.indexedDB?.deleteDatabase('mogu-input-images')
    if (request) request.onerror = (event) => event.preventDefault()
  } catch { /* storage may be disabled */ }
}

export interface Attachment extends Image {
  id: string
  name: string
  /** Decoded size in bytes. */
  size: number
}

/** sniffType reads the type from the file's first bytes; the name or the browser's guess is not trusted. */
export function sniffType(b: Uint8Array): (typeof IMAGE_TYPES)[number] | '' {
  const at = (i: number, ...v: number[]) => v.every((x, j) => b[i + j] === x)
  if (b.length >= 8 && at(0, 0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a)) return 'image/png'
  if (b.length >= 3 && at(0, 0xff, 0xd8, 0xff)) return 'image/jpeg'
  if (b.length >= 6 && (at(0, 0x47, 0x49, 0x46, 0x38, 0x37, 0x61) || at(0, 0x47, 0x49, 0x46, 0x38, 0x39, 0x61))) return 'image/gif'
  if (b.length >= 12 && at(0, 0x52, 0x49, 0x46, 0x46) && at(8, 0x57, 0x45, 0x42, 0x50)) return 'image/webp'
  return ''
}

export function toBase64(b: Uint8Array): string {
  let s = ''
  const step = 0x8000
  for (let i = 0; i < b.length; i += step) s += String.fromCharCode(...b.subarray(i, i + step))
  return btoa(s)
}

export type AddResult = { ok: true; attachment: Attachment } | { ok: false; reason: 'type' | 'size' | 'read' }

/**
 * readImage validates one file against the allowed types and the space left
 * (`used` bytes are already attached) and reads it as base64.
 */
export async function readImage(file: Blob & { name?: string }, used: number): Promise<AddResult> {
  if (file.size + used > MAX_IMAGE_BYTES) return { ok: false, reason: 'size' }
  let bytes: Uint8Array
  try {
    bytes = new Uint8Array(await file.arrayBuffer())
  } catch {
    return { ok: false, reason: 'read' }
  }
  const mimeType = sniffType(bytes)
  if (!mimeType) return { ok: false, reason: 'type' }
  if (bytes.length + used > MAX_IMAGE_BYTES) return { ok: false, reason: 'size' }
  return { ok: true, attachment: { id: localId('img'), name: file.name || 'image', size: bytes.length, mimeType, data: toBase64(bytes) } }
}

/** totalBytes is the decoded size of the attachments. */
export function totalBytes(list: readonly Attachment[]): number {
  return list.reduce((n, a) => n + a.size, 0)
}

/** dataURL previews an attachment (allowed by the page's img-src data:). */
export function dataURL(a: Image): string {
  return (IMAGE_TYPES as readonly string[]).includes(a.mimeType) ? 'data:' + a.mimeType + ';base64,' + a.data : ''
}

/** imageFiles picks the image files of a paste or drop. */
export function imageFiles(items: DataTransfer | null | undefined): File[] {
  if (!items) return []
  const out: File[] = []
  for (const it of Array.from(items.items ?? [])) {
    if (it.kind === 'file' && it.type.startsWith('image/')) {
      const f = it.getAsFile()
      if (f) out.push(f)
    }
  }
  if (!out.length) for (const f of Array.from(items.files ?? [])) if (f.type.startsWith('image/')) out.push(f)
  return out
}
