import type { Image } from '@/protocol/types'

/**
 * Images are shown only from data carried in the transcript: base64 PNG,
 * JPEG, GIF or WebP, turned into data: URLs. Anything else (another type,
 * remote URLs, malformed data) is not shown, so nothing is ever fetched.
 */
const TYPES = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp'])
const BASE64 = /^[A-Za-z0-9+/]+={0,2}$/

export function imageURL(img: Image | undefined | null): string {
  if (!img || typeof img.data !== 'string' || typeof img.mimeType !== 'string') return ''
  const type = img.mimeType.trim().toLowerCase()
  if (!TYPES.has(type)) return ''
  const data = img.data.replace(/\s+/g, '')
  if (!data || data.length % 4 === 1 || !BASE64.test(data)) return ''
  return 'data:' + type + ';base64,' + data
}

/** The displayable images of a list, with their original index. */
export function displayImages(list: Image[] | undefined): { src: string; index: number }[] {
  const out: { src: string; index: number }[] = []
  ;(list ?? []).forEach((img, index) => {
    const src = imageURL(img)
    if (src) out.push({ src, index })
  })
  return out
}
