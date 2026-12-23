import { renderMarkdown } from '@/lib/markdown'
import { t } from '@/lib/i18n'
import { copy } from '@/stores/ui'

/**
 * Helpers of Markdown.vue. Markdown is cached by a stable key (an item ID):
 * a finished message is rendered once and reused across re-renders, tab
 * switches and folds. A streaming text is rendered at most once per frame
 * (larger texts less often).
 */

interface Entry {
  src: string
  version: number
  html: string
}

const cache = new Map<string, Entry>()
const LIMIT = 3000
// Budget the source and highlighted HTML as UTF-16, not just the entry count.
const MAX_BYTES = 16 * 1024 * 1024
let bytes = 0

function size(entry: Entry) {
  return 2 * (entry.src.length + entry.html.length)
}

/** Renders count, for tests and the e2e timing report. */
export const markdownStats = { renders: 0 }

export function cachedMarkdown(id: string, src: string, version = 0, previewFiles = false): string {
  const key = (previewFiles ? 'files:' : 'text:') + id
  const old = cache.get(key)
  if (old) {
    cache.delete(key)
    if (old.src === src && old.version === version) {
      cache.set(key, old)
      return old.html
    }
    bytes -= size(old)
  }
  markdownStats.renders++
  const entry = { src, version, html: renderMarkdown(src, previewFiles) }
  if (size(entry) > MAX_BYTES) return entry.html
  cache.set(key, entry)
  bytes += size(entry)
  while (cache.size > LIMIT || bytes > MAX_BYTES) {
    const [first, evicted] = cache.entries().next().value!
    cache.delete(first)
    bytes -= size(evicted)
  }
  return entry.html
}

/** Milliseconds between renders of a streaming text of this length (0: next frame). */
export function streamDelay(length: number): number {
  if (length > 40_000) return 250
  if (length > 12_000) return 100
  if (length > 4_000) return 40
  return 0
}

/** Runs fn on the next animation frame (or soon, where there are no frames). */
export function nextFrame(fn: () => void): () => void {
  if (typeof requestAnimationFrame === 'function') {
    const id = requestAnimationFrame(fn)
    return () => cancelAnimationFrame(id)
  }
  const id = setTimeout(fn, 16)
  return () => clearTimeout(id)
}

const COPY_ATTR = 'data-code-copy'

const PREVIEW_LINES = 8

// Wrap the overflow without flattening highlighted spans. Hidden text remains
// part of code.textContent for Copy, but not the visible selection.
function codeTail(code: HTMLElement) {
  const existing = code.querySelector<HTMLElement>('[data-code-tail]')
  if (existing) return existing
  const walker = document.createTreeWalker(code, NodeFilter.SHOW_TEXT)
  let lines = 0
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const text = node.textContent ?? ''
    let offset = 0
    while (lines < PREVIEW_LINES) {
      const newline = text.indexOf('\n', offset)
      if (newline < 0) break
      lines++
      offset = newline + 1
    }
    if (lines < PREVIEW_LINES || offset === text.length) continue
    const range = document.createRange()
    range.selectNodeContents(code)
    range.setStart(node, offset)
    const tail = document.createElement('span')
    tail.setAttribute('data-code-tail', '')
    tail.append(range.extractContents())
    code.append(tail)
    return tail
  }
}

/** Add controls only after sanitizing, never to the shared HTML cache. */
export function addCodeButtons(root: HTMLElement | DocumentFragment | null, expanded = new Set<number>()): void {
  if (!root) return
  for (const [index, pre] of root.querySelectorAll('pre').entries()) {
    if (pre.querySelector('[data-code-bar]')) continue
    // Keep the toolbar above the first line and pinned as the code scrolls.
    // The pre already supplies the horizontal padding.
    const bar = document.createElement('div')
    bar.setAttribute('data-code-bar', '')
    bar.className = 'sticky left-0 -mt-2.5 mb-2 flex select-none items-center gap-2 border-b border-line pb-0.5 text-meta text-muted'
    const code = pre.querySelector('code')
    const lang = /(?:^|\s)language-([a-z0-9+#-]+)/.exec(code?.className ?? '')?.[1]
    if (lang) {
      const label = document.createElement('span')
      label.className = 'truncate font-mono'
      label.setAttribute('aria-hidden', 'true')
      label.textContent = lang
      bar.appendChild(label)
    }
    const buttonClass = 'flex min-h-8 items-center gap-1 rounded-control px-1.5 font-sans hover:bg-hover hover:text-fg active:bg-hover'
    const tail = code && codeTail(code)
    if (tail) {
      // Count blank rows too, but not a phantom row after the final newline.
      const text = tail.textContent ?? ''
      let hidden = text.endsWith('\n') ? 0 : 1
      for (let i = text.indexOf('\n'); i >= 0; i = text.indexOf('\n', i + 1)) hidden++
      const fold = document.createElement('button')
      fold.type = 'button'
      fold.className = 'ml-auto bg-accent-soft font-medium whitespace-normal text-accent ' + buttonClass
      fold.setAttribute('data-code-fold', '')
      const refresh = () => {
        const open = expanded.has(index)
        tail.hidden = !open
        fold.setAttribute('aria-expanded', String(open))
        fold.textContent = open ? t('Collapse', '收起')
          : t(`Expand · ${hidden} ${hidden === 1 ? 'line' : 'lines'} hidden`, `展开 · ${hidden} 行未显示`)
      }
      refresh()
      fold.addEventListener('click', () => {
        if (tail.hidden) expanded.add(index)
        else expanded.delete(index)
        refresh()
      })
      bar.appendChild(fold)
    }
    const button = document.createElement('button')
    button.type = 'button'
    button.setAttribute(COPY_ATTR, '')
    button.setAttribute('data-testid', 'code-copy')
    button.className = (tail ? '' : 'ml-auto ') + '-mr-1.5 shrink-0 ' + buttonClass
    button.textContent = t('Copy', '复制')
    bar.appendChild(button)
    pre.prepend(bar)
  }
}

/** Delegated click handler of the code Copy buttons. */
export async function onCodeCopyClick(e: MouseEvent): Promise<void> {
  const target = e.target as HTMLElement | null
  const button = target?.closest?.('[' + COPY_ATTR + ']')
  if (!button) return
  e.preventDefault()
  await copy(button.closest('pre')?.querySelector('code')?.textContent ?? '')
}
