import type { MarkdownIt, Token } from 'markdown-it'

const EXTENSION = /\.(?:png|jpe?g|gif|webp|svg|html?)$/i
const HAS_EXTENSION = /\.(?:png|jpe?g|gif|webp|svg|html?)(?![a-z0-9])/i

/** A filesystem path, not a URL. Never resolve dot segments or decode twice. */
export function previewPath(value: string): string {
  if (!EXTENSION.test(value) || value.includes('//') || !/^[\p{L}\p{M}\p{N}._+() &/-]+$/u.test(value)) return ''
  const path = value.replace(/^\.\//, '')
  if (/^(?:www\.|[^./][^/]*\.[a-z]{2,}\/)/i.test(path)) return ''
  for (const part of path.replace(/^\//, '').split('/')) {
    if (!part || part.trim() !== part) return ''
  }
  return path
}

// Markdown destinations have already been URL-encoded by markdown-it.
function destination(url: string): string {
  try {
    return previewPath(decodeURIComponent(url.replace(/^file:\/\/(?=\/)/i, '')))
  } catch {
    return ''
  }
}

const buttonClass = 'min-h-6 max-w-full wrap-anywhere text-left text-accent underline decoration-accent/40 underline-offset-2 hover:decoration-current'

function openButton(escapedPath: string): string {
  return `<button type="button" data-testid="file-preview-link" class="${buttonClass}" title="${escapedPath}">`
}

// Check whole words rather than searching for a suffix inside a URL.
// Only split familiar prose cues: leading Han characters can be part of a path.
// Match raw text before escaping so paths containing '&' stay intact.
function bareLinks(raw: string, escape: (s: string) => string): string {
  let out = ''
  let last = 0
  const re = /[^\s，。！？、；：（）【】「」《》“”‘’]+/gu
  for (const m of raw.matchAll(re)) {
    const word = m[0]
    const idx = m.index!
    if (idx > last) out += escape(raw.slice(last, idx))
    const suffix = /\.[a-z]{3,4}(\p{Script=Han}*\)?[.,;:!]?)$/iu.exec(word)
    if (!suffix) {
      out += escape(word)
    } else {
      const end = suffix[1]
      const name = word.slice(0, word.length - end.length)
      // A balanced opener belongs to the filename, not to the surrounding prose.
      const start = name.startsWith('(') && name.split('(').length === name.split(')').length ? ''
        : /^\(?(?:请?(?:打开|查看)(?=\.{0,2}\/|[a-z0-9])|\p{Script=Han}*在(?=\.{0,2}\/))?/iu.exec(word)![0]
      const label = name.slice(start.length)
      const path = previewPath(label)
      out += path
        ? escape(start) + openButton(escape(path)) + escape(label) + '</button>' + escape(end)
        : escape(word)
    }
    last = idx + word.length
  }
  if (last < raw.length) out += escape(raw.slice(last))
  return out
}

function markup(token: Token, html: string) {
  token.type = 'html_inline'
  token.content = html
}

/** Only on the opt-in parser. Run after linkify; never scan links or blocks. */
export function installFileLinks(md: MarkdownIt) {
  const external = md.validateLink
  md.validateLink = (url) => external(url) || !!destination(url)
  const escape = md.utils.escapeHtml
  md.core.ruler.after('text_join', 'mogu_files', (state) => {
    for (const block of state.tokens) {
      if (block.type !== 'inline' || !block.children) continue
      // null outside links, '' inside an external link, otherwise the local path.
      let link: string | null = null
      for (const [i, token] of block.children.entries()) {
        if (token.type === 'link_open') {
          link = destination(String(token.attrGet('href')))
          if (link) {
            const fallback = block.children[i + 1]?.type === 'link_close' ? escape(link) : ''
            markup(token, openButton(escape(link)) + fallback)
          }
        } else if (token.type === 'link_close') {
          if (link) markup(token, '</button>')
          link = null
        } else if (link !== null) {
          if (link && token.type === 'image') markup(token, escape(token.content || link))
        } else if (token.type === 'image' || token.type === 'code_inline') {
          const code = token.type === 'code_inline'
          const path = code ? previewPath(token.content) : destination(String(token.attrGet('src')))
          if (!path) continue
          const label = escape(token.content || path)
          markup(token, openButton(escape(path)) + (code ? `<code>${label}</code>` : label) + '</button>')
        } else if (token.type === 'text' && token.content.includes('.') && HAS_EXTENSION.test(token.content)) {
          markup(token, bareLinks(token.content, escape))
        }
      }
    }
  })
}
