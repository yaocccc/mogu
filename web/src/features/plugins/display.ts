import { regionComponents, type ToolCardProps } from '@/ext'
import { oneLine, plainLines, truncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { DisplayRow, PluginSpan } from '@/protocol/types'
import { openInspector, pushInspector } from '@/stores/ui'

export function displayText(spans?: PluginSpan[], fallback?: string) {
  return plainLines(fallback ?? (Array.isArray(spans) ? spans.map(s => s?.text).join('') : ''))
}

let opened = 0
export function openSubsession(props: ToolCardProps, row: DisplayRow, fromDetail = false) {
  const page = regionComponents('tool.subsession').at(-1)
  const action = row.open
  if (!page || action?.kind !== 'subsession' || !Number.isSafeInteger(action.task) || action.task < 0) return
  const show = fromDetail || props.readonly ? pushInspector : openInspector
  show({
    key: 'subsession:' + ++opened,
    title: truncate(oneLine(displayText(row.spans)), 80) || t('Sub-session', '子会话'),
    component: page,
    props: { item: props.item, tab: props.tab, session: props.session, task: action.task, nested: props.readonly },
  })
}

// Mirror the plugin inline subset. Pair only matching delimiters, not HTML,
// links, fences or entities. One pending opener per style bounds malformed input.
export function inlineMarkdown(value?: string) {
  const text = plainLines(value)
  type Style = 'bold' | 'italic' | 'strike' | 'code'
  const marks = new Map<number, Style | 'skip'>()
  const open: Partial<Record<Style, number>> = {}
  const exhausted = new Set<number>()
  const mark = (offset: number, style: Style, width: number) => {
    marks.set(offset, style)
    if (width === 2) marks.set(offset + 1, 'skip')
  }
  const delimiters = /\\[\\*~`]|\*+|~+|`+/g
  let match
  while ((match = delimiters.exec(text))) {
    const token = match[0], start = match.index, end = delimiters.lastIndex
    const n = token.length
    if (token[0] === '\\') {
      marks.set(start, 'skip')
    } else if (token[0] === '`') {
      if (n > 2 || exhausted.has(n)) continue
      const ticks = /`+/g
      ticks.lastIndex = end
      let close
      while ((close = ticks.exec(text)) && close[0].length !== n) { /* find equal width */ }
      if (!close) exhausted.add(n)
      else {
        mark(start, 'code', n)
        mark(close.index, 'code', n)
        delimiters.lastIndex = ticks.lastIndex
      }
    } else {
      const pair = (style: Style, at: number, width: number) => {
        const prev = open[style]
        if (prev !== undefined && !/\s/.test(text[start - 1])) {
          mark(prev, style, width)
          mark(at, style, width)
          delete open[style]
        } else if (end < text.length && !/\s/.test(text[end])) open[style] = at
      }
      if (token === '~~') pair('strike', start, 2)
      if (token[0] === '*' && n <= 3) {
        if (n >= 2) pair('bold', start, 2)
        if (n !== 2) pair('italic', end - 1, 1)
      }
    }
  }
  const spans: PluginSpan[] = []
  const flags: Partial<Record<Style, boolean>> = {}
  let start = 0
  for (let i = 0; i <= text.length; i++) {
    const style = marks.get(i)
    if (i !== text.length && !style) continue
    if (i > start) spans.push({ text: text.slice(start, i), ...flags })
    if (spans.length > 64) return { text }
    if (style && style !== 'skip') flags[style] = !flags[style]
    start = i + 1
  }
  return { text: displayText(spans), spans }
}
