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

/**
 * addCopyButtons puts a Copy button on every code block of rendered Markdown.
 * The buttons are created with DOM calls (no HTML strings) and handled by
 * onCodeCopyClick on the container.
 */
export function addCopyButtons(root: HTMLElement | DocumentFragment | null): void {
  if (!root) return
  for (const pre of Array.from(root.querySelectorAll('pre'))) {
    if (pre.querySelector('[data-code-bar]')) continue
    // Keep the toolbar above the first line and pinned as the code scrolls.
    // The pre already supplies the horizontal padding.
    const bar = document.createElement('div')
    bar.setAttribute('data-code-bar', '')
    bar.className = 'sticky left-0 -mt-2.5 mb-2 flex select-none items-center gap-2 border-b border-line pb-0.5 text-meta text-muted'
    const lang = /(?:^|\s)language-([a-z0-9+#-]+)/.exec(pre.querySelector('code')?.className ?? '')?.[1]
    if (lang) {
      const label = document.createElement('span')
      label.className = 'truncate font-mono'
      label.setAttribute('aria-hidden', 'true')
      label.textContent = lang
      bar.appendChild(label)
    }
    const button = document.createElement('button')
    button.type = 'button'
    button.setAttribute(COPY_ATTR, '')
    button.setAttribute('data-testid', 'code-copy')
    button.className =
      'ml-auto -mr-1.5 flex h-8 shrink-0 items-center gap-1 rounded-control px-1.5 font-sans hover:bg-hover hover:text-fg active:bg-hover'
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
