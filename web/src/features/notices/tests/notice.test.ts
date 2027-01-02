// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { NoticeCodes } from '@/protocol/types'
import { cleanText, oneLine } from '@/lib/format'
import { goFixed, localizedNotice, noticeFacts, noticeLevel, noticeText } from '../notice'
import { extensionStatuses, plainKeepSpaces, widgetLines } from '../extension'

describe('localized notices', () => {
  // The cases of internal/view/notice_test.go, plus the remaining codes.
  const applied = { beforeTokens: 1000, afterTokens: 400, generationMs: 1500, durationMs: 3000, path: 'ignored' }
  const cases: [string, Record<string, unknown>, string, string][] = [
    [
      NoticeCodes.ContextApplied,
      applied,
      'Context compacted: about 1000 → 400 tokens (down 600, 60.0%); generated in 1.5s, 3.0s in total including the wait for a safe boundary. New messages were kept.',
      '上下文已压缩：约 1000 → 400 tokens（减少 600，60.0%）；生成 1.5s，总耗时 3.0s（含等待安全边界）。新增消息已保留。',
    ],
    [
      NoticeCodes.ContextFailed,
      { durationMs: 1000, reason: '超时 timeout' },
      'Background context compaction did not finish (1.0s); the current conversation is not affected. Reason: 超时 timeout',
      '后台上下文压缩未完成（耗时 1.0s），当前对话不受影响。原因：超时 timeout',
    ],
    [NoticeCodes.TierSettingsSaved, { level: 'fast' }, 'Tier set to fast', '档位已设为 fast'],
    [NoticeCodes.TierInvalidLevel, {}, 'Tier setting failed: invalid tier', '档位设置失败：无效的档位'],
    [NoticeCodes.Redacted, { path: '/p/.env' }, 'Sensitive file content hidden: /p/.env', '已隐藏敏感文件内容：/p/.env'],
    [
      NoticeCodes.ContextReady,
      { generationMs: 2340 },
      'Context summary ready (generated in 2.3s); it applies at the next safe boundary.',
      '上下文摘要已就绪，生成耗时 2.3s；将在下一个安全边界应用。',
    ],
    [NoticeCodes.WorkerSettingsSaved, {}, 'Worker settings saved; they apply to the next tasks', 'Worker 设置已保存，后续任务立即生效'],
    [NoticeCodes.WorkerSettingsError, { message: 'disk full' }, 'Saving Worker settings failed: disk full', 'Worker 设置保存失败：disk full'],
    [NoticeCodes.TierSettingsError, { message: 'nope' }, 'Saving the tier setting failed: nope', '保存档位设置失败：nope'],
    [
      NoticeCodes.ContextApplied,
      { beforeTokens: 400, afterTokens: 500 },
      'Context compacted: about 400 → 500 tokens (up 100, 25.0%); generated in 0.0s, 0.0s in total including the wait for a safe boundary. New messages were kept.',
      '上下文已压缩：约 400 → 500 tokens（增加 100，25.0%）；生成 0.0s，总耗时 0.0s（含等待安全边界）。新增消息已保留。',
    ],
    [
      NoticeCodes.ContextApplied,
      { beforeTokens: 0, afterTokens: 0 },
      'Context compacted: about 0 → 0 tokens (unchanged); generated in 0.0s, 0.0s in total including the wait for a safe boundary. New messages were kept.',
      '上下文已压缩：约 0 → 0 tokens（不变）；生成 0.0s，总耗时 0.0s（含等待安全边界）。新增消息已保留。',
    ],
  ]
  it.each(cases)('%s in both languages', (code, params, en, zh) => {
    expect(noticeText(code, params, 'en')).toBe(en)
    expect(noticeText(code, params, 'zh')).toBe(zh)
  })

  it('keeps the message for unknown or missing codes and filters facts', () => {
    expect(noticeText('future.fact', { message: 'x' }, 'en')).toBeNull()
    expect(localizedNotice({ message: 'raw text', code: 'future.fact' }, 'zh')).toBe('raw text')
    expect(localizedNotice({ message: '旧 daemon 中文' }, 'en')).toBe('旧 daemon 中文')
    expect(localizedNotice({ message: '已隐藏敏感文件内容：/a', code: NoticeCodes.Redacted, params: { path: '/a' } }, 'en')).toBe('Sensitive file content hidden: /a')
    expect(noticeFacts(NoticeCodes.ContextApplied, applied)!.path).toBeUndefined()
    expect(noticeText(NoticeCodes.ContextFailed, { reason: 7 as unknown as string }, 'en')).toBe(
      'Background context compaction did not finish (0.0s); the current conversation is not affected. Reason: ',
    )
  })

  it('formats numbers like Go (ties round to even)', () => {
    expect(goFixed(2.5, 0)).toBe('2')
    expect(goFixed(3.5, 0)).toBe('4')
    expect(goFixed(0.25, 1)).toBe('0.2')
    expect(goFixed(0.75, 1)).toBe('0.8')
    expect(goFixed(1.005, 2)).toBe('1.00')
    expect(goFixed(-2.5, 0)).toBe('-2')
    expect(goFixed(-0.4, 0)).toBe('-0')
    expect(goFixed(-0.5, 0)).toBe('-0')
    expect(goFixed(1234.56, 1)).toBe('1234.6')
    // 0.05 is a little above 0.05 in binary: not a tie (×10 would round to 0.5).
    expect(goFixed(0.05, 1)).toBe('0.1')
    expect(goFixed(0.15, 1)).toBe('0.1') // 0.1499… in binary
    expect(goFixed(1.5, 0)).toBe('2')
    expect(goFixed(0.125, 2)).toBe('0.12')
    expect(goFixed(0, 1)).toBe('0.0')
  })

  it('matches Go on tie-like values (outputs of fmt.Sprintf)', () => {
    expect(noticeText(NoticeCodes.ContextApplied, { beforeTokens: 2.5, afterTokens: 2.5, durationMs: 250 }, 'en')).toBe(
      'Context compacted: about 2 → 2 tokens (unchanged); generated in 0.0s, 0.2s in total including the wait for a safe boundary. New messages were kept.',
    )
    expect(noticeText(NoticeCodes.ContextApplied, { beforeTokens: 3, afterTokens: 1.5, generationMs: 50, durationMs: 250 }, 'en')).toBe(
      'Context compacted: about 3 → 2 tokens (down 2, 50.0%); generated in 0.1s, 0.2s in total including the wait for a safe boundary. New messages were kept.',
    )
  })

  it('maps levels and keeps text plain', () => {
    expect(noticeLevel('warning')).toBe('warning')
    expect(noticeLevel('error')).toBe('error')
    expect(noticeLevel('info')).toBe('info')
    expect(noticeLevel(undefined)).toBe('info')
    expect(cleanText('\u001b[31mred\u001b[0m\r\nnext\u0007 <b>x</b>')).toBe('red\nnext <b>x</b>')
    expect(oneLine(' a\n\tb \u001b]8;;http://x\u0007link\u001b]8;;\u0007 ')).toBe('a b link')
  })
})

describe('extension statuses and widgets', () => {
  it('sorts statuses by key and drops empty ones', () => {
    expect(extensionStatuses({ b: 'two', a: '\u001b[1mone\u001b[0m\nline', c: '  ' })).toEqual([
      { key: 'a', text: 'one line' },
      { key: 'b', text: 'two' },
    ])
    expect(extensionStatuses(undefined)).toEqual([])
  })

  it('splits widgets by placement (above the editor by default)', () => {
    const widgets = [
      { key: 'a', lines: ['A1', '\u001b[32mA2\u001b[0m\t|'] },
      { key: 'b', lines: ['B1'], placement: 'belowEditor' },
      { key: 'c', lines: ['C1  '], placement: 'aboveEditor' },
    ]
    expect(widgetLines(widgets, 'aboveEditor')).toEqual(['A1', 'A2    |', 'C1'])
    expect(widgetLines(widgets, 'belowEditor')).toEqual(['B1'])
    expect(plainKeepSpaces('  x  y \r')).toBe('  x  y')
  })
})
