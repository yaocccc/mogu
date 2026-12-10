import MarkdownIt from 'markdown-it'
import type { MarkdownIt as MarkdownItInstance, RendererRule } from 'markdown-it'
import DOMPurify from 'dompurify'
import hljs from 'highlight.js/lib/common'

/**
 * The only path from untrusted Markdown (model replies, tool text) to HTML.
 * Raw HTML in the source is escaped (html:false), the output is sanitized
 * with DOMPurify, links are limited to http(s) and mailto and open in a new
 * tab without a referrer, and images are never loaded: an image becomes a
 * plain link to its source.
 *
 * Only its output (and renderCode's) may be bound with v-html; the places
 * that do are listed in tests/security.test.ts.
 */
const md: MarkdownItInstance = new MarkdownIt({
  html: false,
  linkify: true,
  breaks: false,
  typographer: false,
  highlight(code: string, lang: string): string {
    try {
      if (lang && hljs.getLanguage(lang)) {
        return '<pre class="hljs"><code>' + hljs.highlight(code, { language: lang, ignoreIllegals: true }).value + '</code></pre>'
      }
    } catch {
      /* plain below */
    }
    return '<pre class="hljs"><code>' + md.utils.escapeHtml(code) + '</code></pre>'
  },
})

const SAFE_LINK = /^(?:https?:|mailto:)/i

md.validateLink = (url: string) => SAFE_LINK.test(url.trim())

// Images: show the alt text as a link instead of fetching anything.
const imageRule: RendererRule = (tokens, idx) => {
  const token = tokens[idx]
  const src = String(token.attrGet('src') ?? '')
  const alt = md.utils.escapeHtml(token.content || src)
  if (!SAFE_LINK.test(src)) return alt
  return '<a href="' + md.utils.escapeHtml(src) + '">' + alt + '</a>'
}
md.renderer.rules.image = imageRule

let hooked = false
function hook() {
  if (hooked) return
  hooked = true
  DOMPurify.addHook('afterSanitizeAttributes', (node) => {
    if (node.nodeName.toUpperCase() === 'A') {
      const href = node.getAttribute('href') ?? ''
      if (!SAFE_LINK.test(href)) node.removeAttribute('href')
      node.setAttribute('target', '_blank')
      node.setAttribute('rel', 'noopener noreferrer')
    }
  })
}

const PURIFY = {
  ALLOWED_TAGS: [
    'a', 'p', 'br', 'hr', 'strong', 'em', 'del', 's', 'code', 'pre', 'blockquote',
    'ul', 'ol', 'li', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
    'table', 'thead', 'tbody', 'tr', 'th', 'td', 'span', 'div',
  ],
  ALLOWED_ATTR: ['href', 'class', 'start', 'align', 'colspan', 'rowspan', 'target', 'rel'],
  ALLOWED_URI_REGEXP: /^(?:https?:|mailto:)/i,
  FORBID_TAGS: ['img', 'style', 'script', 'iframe', 'svg', 'math', 'form', 'input'],
}

export function sanitizeHTML(html: string): string {
  hook()
  return DOMPurify.sanitize(html, PURIFY) as unknown as string
}

/** Markdown to sanitized HTML. */
export function renderMarkdown(src: string | undefined | null): string {
  if (!src) return ''
  return sanitizeHTML(md.render(src))
}

/** Highlighted, sanitized HTML of a code block in a known language (or plain). */
export function renderCode(code: string, lang = ''): string {
  let html: string
  try {
    html = lang && hljs.getLanguage(lang) ? hljs.highlight(code, { language: lang, ignoreIllegals: true }).value : md.utils.escapeHtml(code)
  } catch {
    html = md.utils.escapeHtml(code)
  }
  return sanitizeHTML('<pre class="hljs"><code>' + html + '</code></pre>')
}
