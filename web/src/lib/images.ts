import type { Image } from '@/protocol/types'

/**
 * Images are shown only from in-memory or transcript base64 PNG, JPEG, GIF or
 * WebP data turned into data: URLs. Anything else is dropped so nothing is
 * ever fetched remotely.
 */
export const IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'] as const
const ALLOWED_TYPES = new Set<string>(IMAGE_TYPES)
const BASE64 = /^[A-Za-z0-9+/]+={0,2}$/

const urlCache = new WeakMap<Image, { mimeType: string; data: string; url: string }>()

export function imageURL(img: Image | undefined | null): string {
  if (!img || typeof img.data !== 'string' || typeof img.mimeType !== 'string') return ''
  const cached = urlCache.get(img)
  if (cached && cached.mimeType === img.mimeType && cached.data === img.data) return cached.url
  const type = img.mimeType.trim().toLowerCase()
  let url = ''
  if (ALLOWED_TYPES.has(type)) {
    const data = img.data.replace(/\s+/g, '')
    if (data && data.length % 4 !== 1 && BASE64.test(data)) url = 'data:' + type + ';base64,' + data
  }
  urlCache.set(img, { mimeType: img.mimeType, data: img.data, url })
  return url
}

/** The displayable images of a list, with their original index. */
export function displayImages(list: Image[] | undefined): { src: string; index: number }[] {
  return (list ?? []).flatMap((img, index) => {
    const src = imageURL(img)
    return src ? [{ src, index }] : []
  })
}
