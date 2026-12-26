import createDOMPurify from 'dompurify'
import { Codes, type FSPreviewResult } from '@/protocol/types'
import { MoguError } from '@/protocol/errors'

const MiB = 1024 * 1024
const formats = new Map([
  ['image/png', /\.png$/i], ['image/jpeg', /\.jpe?g$/i], ['image/webp', /\.webp$/i],
  ['image/gif', /\.gif$/i], ['image/svg+xml', /\.svg$/i], ['text/html', /\.html?$/i],
])

export type Preview = { path: string; image: string } | { path: string; html: string }

/** Treat the wire result as untrusted too. No MIME parameters, URL-safe base64 or text fallback. */
export function decodePreview({ path, mimeType, data }: FSPreviewResult): Preview {
  if (typeof path !== 'string' || /[:\\\x00-\x1f]/.test(path) ||
      path.replace(/^(?:\.\.\/)+/, '').split('/').some(p => !p || p === '.' || p === '..') ||
      !formats.get(mimeType)?.test(path) || typeof data !== 'string' || !data || data.length % 4) {
    throw new Error('Invalid file preview')
  }
  const limit = mimeType === 'text/html' || mimeType === 'image/svg+xml' ? MiB : 8 * MiB
  const size = data.length / 4 * 3 - (data.endsWith('==') ? 2 : data.endsWith('=') ? 1 : 0)
  if (size > limit) throw new MoguError(Codes.Unavailable, '', { reason: 'too_large' })
  const bytes = atob(data)
  if (btoa(bytes) !== data) throw new Error('Invalid base64')
  // SVG, like a raster, is only ever decoded in the browser's image context.
  if (mimeType !== 'text/html') return { path, image: `data:${mimeType};base64,${data}` }
  const html = new TextDecoder('utf-8', { fatal: true }).decode(Uint8Array.from(bytes, c => c.charCodeAt(0)))
  return { path, html: staticDocument(html) }
}

const policy = "default-src 'none'; base-uri 'none'; form-action 'none'; script-src 'none'; frame-src 'none'; object-src 'none'; connect-src 'none'; font-src 'none'; style-src 'unsafe-inline'; img-src data:"
const dataImage = /^data:image\/(?:png|jpeg|gif|webp|svg\+xml);base64,[a-z0-9+/]+=*$/i

// Keep ordinary CSS, not imports, escapes or resource-bearing functions. The
// frame CSP is unconditional, including for computed CSS values and new syntax.
function staticCSS(css: string): string {
  const plain = css.replace(/\/\*[\s\S]*?(?:\*\/|$)/g, '').replace(/@import[^;{}@]*;/gi, '')
    .replace(/@font-face\s*\{[^{}]*\}/gi, '')
  if (/\\|<\/|@import|@font-face|(?:image(?:-set)?|src|paint|expression)\s*\(/i.test(plain)) return ''
  // Ambiguous/nested URL syntax is not useful to a static preview. Only a
  // complete raster data URL survives; SVG is restricted to img elements.
  return plain.replace(/url\s*\((?:(\s*"[^"]*"\s*|\s*'[^']*'\s*|[^()'"]*)\))?/gi, (_, value?: string) => {
    const url = value?.trim().replace(/^['"]|['"]$/g, '') ?? ''
    return dataImage.test(url) && !/^data:image\/svg/i.test(url) ? `url("${url}")` : 'none'
  })
}

/** Parse in a detached document without a browsing context. Never give raw
 * markup to the page, even temporarily, or use the Markdown instance's hooks. */
function staticDocument(html: string): string {
  const purify = createDOMPurify(window)
  if (!purify.isSupported) throw new Error('Sanitizer unavailable')
  const doc = document.implementation.createHTMLDocument('')
  const root = doc.createElement('body')
  const range = doc.createRange()
  range.selectNodeContents(root)
  // Fragment parsing ignores the body tag. Carry its presentation on a
  // temporary void element, still subject to the same sanitizer as all input.
  root.append(range.createContextualFragment(html.replace(/<body(?=\s)/i, '<br data-preview-body')))
  const clean = purify.sanitize(root, {
    IN_PLACE: true, RETURN_DOM: true, ALLOW_DATA_ATTR: false, ALLOW_ARIA_ATTR: false,
    ALLOWED_NAMESPACES: ['http://www.w3.org/1999/xhtml'],
    ALLOWED_TAGS: [
      'body', 'style', 'main', 'article', 'section', 'header', 'footer', 'nav', 'aside',
      'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'div', 'p', 'span', 'br', 'hr', 'a', 'b', 'i', 'u', 's',
      'em', 'strong', 'mark', 'del', 'ins', 'small', 'sub', 'sup', 'pre', 'code', 'kbd', 'blockquote',
      'ul', 'ol', 'li', 'dl', 'dt', 'dd', 'figure', 'figcaption', 'img', 'table', 'caption', 'thead',
      'tbody', 'tfoot', 'tr', 'td', 'th', 'colgroup', 'col',
    ],
    ALLOWED_ATTR: ['class', 'id', 'style', 'dir', 'lang', 'alt', 'src', 'width', 'height', 'align', 'colspan', 'rowspan', 'start', 'data-preview-body'],
  })
  if (!(clean instanceof HTMLBodyElement) || clean !== root) throw new Error('Invalid preview document')
  for (const el of clean.querySelectorAll('[src]')) {
    if (el.localName !== 'img' || !dataImage.test(el.getAttribute('src')!)) el.removeAttribute('src')
  }
  for (const el of clean.querySelectorAll('[style]')) el.setAttribute('style', staticCSS(el.getAttribute('style')!))
  for (const el of clean.querySelectorAll('style')) el.textContent = staticCSS(el.textContent ?? '')
  const body = clean.querySelector('br[data-preview-body]')
  if (body) {
    for (const attr of ['style', 'class', 'id', 'dir', 'lang']) {
      if (body.hasAttribute(attr)) clean.setAttribute(attr, body.getAttribute(attr)!)
    }
    body.remove()
  }
  return `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="${policy}"><meta charset="utf-8"></head>${clean.outerHTML}</html>`
}
