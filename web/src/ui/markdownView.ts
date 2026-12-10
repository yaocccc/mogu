import { renderMarkdown } from '@/lib/markdown'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { toast } from '@/stores/ui'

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

/** Renders count, for tests and the e2e timing report. */
export const markdownStats = { renders: 0 }

export function cachedMarkdown(key: string, src: string, version = 0): string {
  const hit = cache.get(key)
  if (hit && hit.src === src && hit.version === version) {
    // Refresh the LRU position.
    cache.delete(key)
    cache.set(key, hit)
    return hit.html
  }
  markdownStats.renders++
  const html = renderMarkdown(src)
  cache.delete(key)
  cache.set(key, { src, version, html })
  if (cache.size > LIMIT) {
    const first = cache.keys().next().value
    if (first !== undefined) cache.delete(first)
  }
  return html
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
export function addCopyButtons(root: HTMLElement | null): void {
  if (!root) return
  for (const pre of Array.from(root.querySelectorAll('pre'))) {
    if (pre.querySelector('[data-code-bar]')) continue
    // A quiet corner: the fence language and Copy, shown on hover or focus.
    const bar = document.createElement('div')
    bar.setAttribute('data-code-bar', '')
    bar.className =
      'pointer-events-none absolute top-1.5 right-1.5 flex items-center gap-1.5 opacity-0 transition-opacity group-hover/code:opacity-100 focus-within:opacity-100'
    const lang = /(?:^|\s)language-([a-z0-9+#-]+)/.exec(pre.querySelector('code')?.className ?? '')?.[1]
    if (lang) {
      const label = document.createElement('span')
      label.className = 'font-sans text-caption text-dim'
      label.setAttribute('aria-hidden', 'true')
      label.textContent = lang
      bar.appendChild(label)
    }
    const button = document.createElement('button')
    button.type = 'button'
    button.setAttribute(COPY_ATTR, '')
    button.setAttribute('data-testid', 'code-copy')
    button.className =
      'pointer-events-auto rounded-control border border-line bg-elevated px-1.5 py-0.5 font-sans text-caption text-muted hover:text-fg'
    button.textContent = t('Copy', '复制')
    bar.appendChild(button)
    pre.classList.add('relative', 'group/code')
    pre.appendChild(bar)
  }
}

/** Delegated click handler of the code Copy buttons. */
export async function onCodeCopyClick(e: MouseEvent): Promise<void> {
  const target = e.target as HTMLElement | null
  const button = target?.closest?.('[' + COPY_ATTR + ']')
  if (!button) return
  e.preventDefault()
  const pre = button.closest('pre')
  const code = pre?.querySelector('code')
  const ok = await copyText(code?.textContent ?? '')
  toast(ok ? 'success' : 'error', ok ? t('Copied', '已复制') : t('Copy failed', '复制失败'), { ms: 1500 })
}
