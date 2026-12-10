import { NoticeCodes } from '@/protocol/types'
import type { NoticeParams, Notify } from '@/protocol/types'
import type { Language } from '@/lib/i18n'

/**
 * Localized notices. session.notify may carry a known `code` with `params`
 * (internal/view/notice.go); the client then writes the text in its own
 * language. An unknown or missing code shows `message` unchanged, so older
 * daemons and plain Pi notices keep working. This is a port of
 * view.NoticeFacts / view.NoticeText and must produce the same strings.
 */

/** goFixed formats like Go's fmt "%.<digits>f": exact ties round to even. */
export function goFixed(x: number, digits: number): string {
  if (Number.isNaN(x)) return 'NaN'
  if (!Number.isFinite(x)) return x > 0 ? '+Inf' : '-Inf'
  // Both round the exact binary value; they differ only on exact ties,
  // which toFixed rounds away from zero. x*10^d is exactly n+½ only when
  // x = j/2^(d+1) with j odd (5^d must divide the odd numerator), and
  // scaling by a power of two is exact, so this test has no rounding error.
  const j = x * 2 ** (digits + 1)
  if (Number.isInteger(j) && Math.abs(j) % 2 === 1) {
    const v = Math.abs(j) * 5 ** digits // odd: |x|·10^d = v/2
    if (Number.isSafeInteger(v)) {
      const lo = (v - 1) / 2
      const n = lo % 2 === 0 ? lo : lo + 1 // half to even
      const s = String(n).padStart(digits + 1, '0')
      const body = digits ? s.slice(0, -digits) + '.' + s.slice(-digits) : s
      return (x < 0 ? '-' : '') + body
    }
  }
  return x.toFixed(digits)
}

const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)
const str = (v: unknown): string => (typeof v === 'string' ? v : '')

/** noticeFacts keeps only the parameters a known code uses (NoticeFacts). */
export function noticeFacts(code: string, p: NoticeParams | undefined | null): NoticeParams | null {
  const q = p ?? {}
  switch (code) {
    case NoticeCodes.Autonamed:
      return { name: str(q.name), contextTokens: num(q.contextTokens), durationMs: num(q.durationMs) }
    case NoticeCodes.Redacted:
      return { path: str(q.path) }
    case NoticeCodes.ContextReady:
      return { generationMs: num(q.generationMs) }
    case NoticeCodes.ContextApplied:
      return { beforeTokens: num(q.beforeTokens), afterTokens: num(q.afterTokens), generationMs: num(q.generationMs), durationMs: num(q.durationMs) }
    case NoticeCodes.ContextFailed:
      return { durationMs: num(q.durationMs), reason: str(q.reason) }
    case NoticeCodes.WorkerSettingsSaved:
    case NoticeCodes.CodexInvalidLevel:
      return {}
    case NoticeCodes.WorkerSettingsError:
    case NoticeCodes.CodexSettingsError:
      return { message: str(q.message) }
    case NoticeCodes.CodexSettingsSaved:
      return { level: str(q.level) }
  }
  return null
}

/**
 * noticeText formats a known notice in Chinese for "zh" and in English
 * otherwise; parameter values are inserted as they are. Null for an
 * unknown code.
 */
export function noticeText(code: string, params: NoticeParams | undefined | null, lang: Language | string): string | null {
  const p = noticeFacts(code, params)
  if (!p) return null
  const zh = lang === 'zh'
  const pick = (en: string, cn: string) => (zh ? cn : en)
  const f0 = (v: number | undefined) => goFixed(num(v), 0)
  const f1 = (v: number | undefined) => goFixed(num(v), 1)
  const secs = (ms: number | undefined) => f1(num(ms) / 1000)
  switch (code) {
    case NoticeCodes.Autonamed:
      return zh
        ? `会话已自动命名：${p.name} [${f0(p.contextTokens)} tokens ${secs(p.durationMs)}s]`
        : `Session auto-named: ${p.name} [${f0(p.contextTokens)} tokens ${secs(p.durationMs)}s]`
    case NoticeCodes.Redacted:
      return pick('Sensitive file content hidden: ', '已隐藏敏感文件内容：') + p.path
    case NoticeCodes.ContextReady:
      return zh
        ? `上下文摘要已就绪，生成耗时 ${secs(p.generationMs)}s；将在下一个安全边界应用。`
        : `Context summary ready (generated in ${secs(p.generationMs)}s); it applies at the next safe boundary.`
    case NoticeCodes.ContextApplied: {
      const before = num(p.beforeTokens)
      let change = pick('unchanged', '不变')
      let delta = before - num(p.afterTokens)
      if (delta !== 0) {
        let direction = pick('down', '减少')
        if (delta < 0) {
          direction = pick('up', '增加')
          delta = -delta
        }
        change = `${direction} ${f0(delta)}`
        if (before > 0) change += (zh ? '，' : ', ') + f1((delta / before) * 100) + '%'
      }
      return zh
        ? `上下文已压缩：约 ${f0(p.beforeTokens)} → ${f0(p.afterTokens)} tokens（${change}）；生成 ${secs(p.generationMs)}s，总耗时 ${secs(p.durationMs)}s（含等待安全边界）。新增消息已保留。`
        : `Context compacted: about ${f0(p.beforeTokens)} → ${f0(p.afterTokens)} tokens (${change}); generated in ${secs(p.generationMs)}s, ${secs(p.durationMs)}s in total including the wait for a safe boundary. New messages were kept.`
    }
    case NoticeCodes.ContextFailed:
      return zh
        ? `后台上下文压缩未完成（耗时 ${secs(p.durationMs)}s），当前对话不受影响。原因：${p.reason}`
        : `Background context compaction did not finish (${secs(p.durationMs)}s); the current conversation is not affected. Reason: ${p.reason}`
    case NoticeCodes.WorkerSettingsSaved:
      return pick('Worker settings saved; they apply to the next tasks', 'Worker 设置已保存，后续任务立即生效')
    case NoticeCodes.WorkerSettingsError:
      return pick('Saving Worker settings failed: ', 'Worker 设置保存失败：') + p.message
    case NoticeCodes.CodexSettingsSaved:
      return pick('Codex tier set to ', 'Codex 档位已设为 ') + p.level
    case NoticeCodes.CodexInvalidLevel:
      return pick('Codex setting failed: invalid tier', 'Codex 设置失败：无效的档位')
    case NoticeCodes.CodexSettingsError:
      return pick('Saving the Fast setting failed: ', '保存 Fast 配置失败：') + p.message
  }
  return null
}

/** localizedNotice is the text to show for a notify event (localizedNotice in the TUI). */
export function localizedNotice(v: Pick<Notify, 'message' | 'code' | 'params'>, lang: Language | string): string {
  if (!v.code) return v.message ?? ''
  return noticeText(v.code, v.params, lang) ?? v.message ?? ''
}

export type NoticeLevel = 'info' | 'warning' | 'error'

/** noticeLevel maps a notify level onto a toast style. */
export function noticeLevel(level: string | undefined): NoticeLevel {
  return level === 'error' ? 'error' : level === 'warning' ? 'warning' : 'info'
}

// Terminal escapes (CSI, OSC, other ESC sequences) and control characters.
// eslint-disable-next-line no-control-regex
const ESCAPES = /\u001b\[[0-?]*[ -/]*[@-~]|\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)?|\u001b[@-Z\\-_]|[\u0000-\u0008\u000b-\u001f\u007f\u0080-\u009f]/g

/** cleanText removes terminal escapes and control characters, keeping line breaks and tabs. */
export function cleanText(s: string | undefined | null): string {
  return (s ?? '').replace(/\r\n?/g, '\n').replace(ESCAPES, '').trim()
}

/** plainLine makes extension text one safe line: escapes and control characters removed. */
export function plainLine(s: string | undefined | null): string {
  return (s ?? '').replace(ESCAPES, '').replace(/[\t\n\r]+/g, ' ').replace(/\s+/g, ' ').trim()
}
