import type { Item } from '@/protocol/types'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import { arr, obj, parseJSON, str } from '@/lib/values'
import { detailsOf } from './util'
import { parseDiff, type DiffRow } from './diff'

export function fileChanges(item: Item) {
  return arr(typeof item.arguments === 'string' ? parseJSON(item.arguments) : item.arguments)
}

export function fileSummary(item: Item): string {
  const files = fileChanges(item)
  const path = oneLine(str(obj(files[0])?.path))
  return files.length > 1 ? path + ' · +' + (files.length - 1) : path || oneLine(item.text)
}

export function fileStatus(item: Item): string {
  if (item.error) {
    switch (detailsOf(item).status) {
      case 'declined': return t('Declined · proposed changes', '已拒绝 · 拟议变更')
      case 'interrupted': return t('Interrupted · completion not confirmed', '已中断 · 未确认完成')
      default: return t('Failed · completion not confirmed', '执行失败 · 未确认完成')
    }
  }
  if (item.running) return t('In progress · preview', '进行中 · 预览')
  return item.hasResult ? t('Changes applied', '已应用变更') : t('Completion not confirmed', '未确认完成')
}

export function filePatch(value: unknown) {
  const file = obj(value)
  const kind = obj(file?.kind)
  const type = str(kind?.type)
  const path = oneLine(str(file?.path)) || t('(unknown path)', '（路径未知）')
  const dest = type === 'update' ? str(kind?.move_path) : ''
  const label = type === 'add' ? t('Add', '新增') : type === 'delete' ? t('Delete', '删除')
    : dest ? t('Move', '移动') : type === 'update' ? t('Update', '修改') : ''
  const name = path + (dest ? ' → ' + oneLine(dest) : '')
  // Only updates contain a unified diff. In additions/deletions even leading
  // signs, spaces and numbers belong to the original source.
  let raw = str(file?.diff).replace(/\r\n/g, '\n')
  const moved = '\n\nMoved to: ' + dest
  if (dest && raw.endsWith(moved)) raw = raw.slice(0, -moved.length)
  const text = plainLines(raw)
  let rows: DiffRow[] = []
  if (text && (type === 'add' || type === 'delete')) {
    rows = text.replace(/\n$/, '').split('\n').map((line, i) => type === 'add'
      ? { kind: '+', text: line, old: 0, new: i + 1 }
      : { kind: '-', text: line, old: i + 1, new: 0 })
  } else if (text) {
    rows = parseDiff(text, false)
  }
  let added = 0, removed = 0
  for (const row of rows) {
    if (row.kind === '+') added++
    if (row.kind === '-') removed++
  }
  return { label, name, rows, added, removed }
}
