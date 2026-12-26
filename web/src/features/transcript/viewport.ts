import { computed, nextTick, onBeforeUnmount, onMounted, useTemplateRef, watch, type Ref } from 'vue'
import type { SessionViewport } from '@/stores/sessions'
import type { Block } from './blocks'

type Anchor = NonNullable<SessionViewport['anchor']>

// Stacked wrappers, in document order. Don't force layout of every lazy
// block just to find the reading anchor or the nearby placeholders.
export function firstBelow(nodes: HTMLCollection, top: number) {
  let lo = 0, hi = nodes.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (nodes[mid].getBoundingClientRect().bottom > top) hi = mid
    else lo = mid + 1
  }
  return lo
}

// Only descend into the visible turn and (if open) its visible tool card.
// The first intersecting part can start *above* the scrollport.
function firstInView(content: HTMLElement, top: number): HTMLElement | undefined {
  const rows = content.firstElementChild?.children
  if (!rows) return
  let i = firstBelow(rows, top)
  if (rows[i]?.hasAttribute('data-history-control')) i++
  const row = rows[i] as HTMLElement | undefined
  if (!row?.dataset.historyBlock) return
  const turn = row.firstElementChild
  if (turn?.getAttribute('data-role') !== 'assistant') return row
  const part = turn.children[firstBelow(turn.children, top)] as HTMLElement | undefined
  if (!part?.dataset.historyPart) return row
  if (part.dataset.historyPart.startsWith('tools:')) {
    const body = part.querySelector('[data-testid="tool-group-body"]')
    if (body) {
      const card = body.children[firstBelow(body.children, top)] as HTMLElement | undefined
      if (card?.dataset.historyTool && card.getBoundingClientRect().top <= top) return card
    }
  }
  return part
}

function location(node: HTMLElement, offset: number): Anchor {
  const { historyPart, historyTool, historyBlock, itemIndex } = node.dataset
  return {
    kind: historyTool ? 'tool' : historyPart ? 'part' : 'block',
    key: historyTool ?? historyPart ?? historyBlock!,
    index: Number(itemIndex),
    offset,
  }
}

function resolve(content: HTMLElement, blocks: Block[], anchor: Anchor) {
  const find = (kind: string, key: string) =>
    content.querySelector<HTMLElement>(`[data-history-${kind}="${CSS.escape(key)}"]`)
  const exact = find(anchor.kind, anchor.key)
  if (exact) return exact

  // A folded row falls back to its group header. A deferred item may
  // have become part of a turn; a hidden thought yields to the next part.
  for (const block of blocks) {
    if (block.kind !== 'turn') {
      if (block.index >= anchor.index) return find('block', block.key)
      continue
    }
    if (block.index + block.items.length <= anchor.index) continue
    for (const part of block.parts) {
      const end = part.kind === 'tools' ? part.indexes.at(-1)! : part.index
      if (end >= anchor.index) return find('part', part.key)
    }
  }
  // The old tail itself was removed. Ignore turns made entirely of hidden thoughts.
  for (let i = blocks.length - 1; i >= 0; i--) {
    const block = blocks[i]
    if (block.kind !== 'turn') return find('block', block.key)
    const last = block.parts.at(-1)
    if (last) return find('part', last.key)
  }
  return null
}

/** Follow and reading position belong to the viewport, not to history
 * requests. The same scrollport can serve several sessions and recordings. */
export function useViewport(
  viewport: Ref<SessionViewport>, blocks: Ref<Block[]>, submitting: Ref<boolean>, tail: Ref<readonly unknown[]>,
  measureSoon: () => void,
) {
  const scroller = useTemplateRef<HTMLElement>('scroller')
  const content = useTemplateRef<HTMLElement>('content')
  const following = computed(() => viewport.value.following)
  const unseen = computed(() => viewport.value.unseen)
  // Keep the owner of the *rendered* DOM until the pre-patch watcher runs.
  let view = viewport.value
  // Zero is a recent timestamp during the first 600 ms of a page. A layout
  // change can scroll the view before the resize callback.
  let intentAt: number | undefined
  let observer: ResizeObserver | undefined
  let node: HTMLElement | undefined

  function clearNode() {
    node = undefined
    if (content.value?.style.marginBottom) content.value.style.marginBottom = ''
  }

  function snapshot() {
    const el = scroller.value
    if (!el || view.following || !content.value) return
    const top = el.getBoundingClientRect().top
    view.scrollTop = el.scrollTop
    node = firstInView(content.value, top)
    view.anchor = node && location(node, node.getBoundingClientRect().top - top)
  }

  function distance(el: HTMLElement): number {
    return el.scrollHeight - el.scrollTop - el.clientHeight
  }
  function toBottom(smooth = false) {
    const el = scroller.value
    if (!el) return
    view.following = true
    view.unseen = false
    view.anchor = undefined
    intentAt = undefined
    clearNode()
    if (smooth && typeof el.scrollTo === 'function') el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
    else el.scrollTop = el.scrollHeight
  }
  /** A gesture of the user: only those stop following (content growth never does). */
  function intent() {
    intentAt = performance.now()
  }
  // Only change transcript following when the gesture reaches this viewport.
  function scrollingCode(target: EventTarget | null, up: boolean) {
    const code = target instanceof Element && target.closest<HTMLElement>('[data-code-preview]')
    return code && (up ? code.scrollTop > 0 : distance(code) > 0)
  }
  function onWheel(e: WheelEvent) {
    if (scrollingCode(e.target, e.deltaY < 0)) return
    intent()
    if (e.deltaY < 0) view.following = false
    else if (e.deltaY > 0 && content.value?.style.marginBottom) toBottom()
  }
  // Keep the header in place on expansion. On collapse from the footer
  // the browser has scrolled back to the preview: discard the old offset
  // inside the now-hidden rows before ResizeObserver tries to restore it.
  function onCodeFold(e: MouseEvent) {
    if (!(e.target instanceof Element) || !e.target.closest('[data-code-fold]')) return
    const el = scroller.value
    if (el && distance(el) > 0) view.following = false
    snapshot()
  }
  function onKey(e: KeyboardEvent) {
    if (e.defaultPrevented || e.isComposing) return
    if (!['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '].includes(e.key)) return
    if (e.target instanceof Element) {
      const control = e.target.closest('input, textarea, select, [contenteditable], dialog, [role="dialog"], [data-testid="inline-dialogs"]')
      if (control && scroller.value?.contains(control)) return
      if (e.key === ' ' && e.target.closest('button, [role="button"]')) return
    }
    const up = ['PageUp', 'ArrowUp', 'Home'].includes(e.key) || (e.key === ' ' && e.shiftKey)
    if (scrollingCode(e.target, up)) return
    intent()
    if (up) view.following = false
    else if (content.value?.style.marginBottom) toBottom()
  }
  function onScroll() {
    const el = scroller.value
    if (!el) return
    measureSoon()
    // The clamp can dispatch scroll *before* ResizeObserver. Neither it nor
    // the scroll event for our own correction means the reader went to Latest.
    if (clamped(el)) return restore()
    const { anchor, scrollTop } = view
    if (anchor && scrollTop === el.scrollTop) return
    if (distance(el) < 24 && (!anchor || el.scrollTop > scrollTop)) {
      view.following = true
      view.unseen = false
      view.anchor = undefined
      clearNode()
    } else if (intentAt !== undefined && performance.now() - intentAt < 600) view.following = false
    if (content.value?.style.marginBottom) fitAnchor(el, el.scrollTop)
    snapshot()
  }

  // A fold forced us to the end if the previous offset is no longer reachable.
  function clamped(el: HTMLElement) {
    return view.anchor && view.scrollTop > el.scrollHeight - el.clientHeight + 0.5 && distance(el) < 1
  }

  // When the lost height was below the reader, the anchor itself may now lie
  // beyond the native scroll range. Keep only the missing space, reclaiming it
  // as the reader scrolls up, output grows or following resumes.
  function fitAnchor(el: HTMLElement, target: number) {
    const body = content.value
    if (!body || (!body.style.marginBottom && target <= el.scrollHeight - el.clientHeight)) return
    const missing = Math.ceil(target + el.clientHeight - body.offsetHeight)
    body.style.marginBottom = missing > 0 ? `${missing}px` : ''
  }

  function restore() {
    const el = scroller.value
    const body = content.value
    if (!el || !body) return
    if (view.following) return toBottom()
    const { anchor } = view
    if (!anchor) return snapshot()
    if (!node || !body.contains(node)) {
      node = resolve(body, blocks.value, anchor) ?? undefined
      if (!node) return
    }
    const top = el.getBoundingClientRect().top
    const rect = node.getBoundingClientRect()
    // A folded anchor may itself now be shorter than its old reading offset.
    const offset = anchor.offset + rect.height <= 0 ? 0 : anchor.offset
    const delta = rect.top - top - offset
    const target = el.scrollTop + delta
    fitAnchor(el, target)
    if (Math.abs(delta) > 0.5) el.scrollTop = target
    view.scrollTop = el.scrollTop
    view.anchor = location(node, offset)
  }

  // A wheel step can land between the last scroll event and a patch or
  // unmount. Capture before Vue replaces nodes, but never adopt a clamp.
  function captureMotion() {
    const el = scroller.value
    if (el && !view.following && (!view.anchor || (el.scrollTop !== view.scrollTop && !clamped(el)))) snapshot()
  }
  function render(entering: boolean) {
    const previous = view.tail
    if (!view.following) {
      if (previous && tail.value.some((v, i) => v !== previous[i])) view.unseen = true
      if (entering && scroller.value) scroller.value.scrollTop = view.scrollTop
    }
    view.tail = tail.value
    restore()
    measureSoon()
  }
  watch([viewport, blocks], ([next]) => {
    captureMotion()
    if (next === view) return
    clearNode()
    intentAt = undefined
    view = next
  })
  watch([viewport, blocks, tail], ([next], [old]) => render(next !== old), { flush: 'post' })

  // Follow each new send, even an image-only message or a repeated prompt.
  // A background send becoming visible on a tab switch isn't a new send.
  watch([viewport, submitting], ([session, started], [oldSession, old]) => {
    if (session !== oldSession || !started || old) return
    nextTick(() => { if (viewport.value === session) toBottom() })
  }, { flush: 'sync' })

  onMounted(() => {
    render(true)
    if (typeof ResizeObserver !== 'undefined' && content.value) {
      observer = new ResizeObserver(() => {
        captureMotion()
        restore()
        measureSoon()
      })
      observer.observe(content.value)
      if (scroller.value) observer.observe(scroller.value)
    }
  })
  onBeforeUnmount(() => {
    observer?.disconnect()
    captureMotion()
  })
  return { scroller, following, unseen, toBottom, onScroll, onWheel, intent, onKey, onCodeFold }
}
