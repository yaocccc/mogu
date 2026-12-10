import { afterEach, describe, expect, test } from 'vitest'
import { language } from '@/lib/i18n'
import { CONTRACT_PREFIX, FOLD_KEEP, contractMarkdown, fenced, fieldMarkdown, foldable, parseContract, reportItems, reportMarkdown, splitContract } from './format'
import { parseFirst, writeJSON } from './json'

// Vectors from Mogu internal/tui/worker_format_test.go (ported from pi-goui).

afterEach(() => {
  language.value = 'en'
})

function contractPrompt(files: number): string {
  const paths = Array.from({ length: files }, (_, i) => 'file-' + i + '.go')
  const raw = JSON.stringify({ objective: '修复 **问题**', mode: 'implement', allowedPaths: paths, preExistingUserChanges: paths, acceptanceCriteria: ['tests pass'] })
  return CONTRACT_PREFIX + raw + '\n最终仅返回 JSON；格式：\n{"status":"completed"}'
}

describe('contract', () => {
  test('formats a real contract in both languages, values as sent', () => {
    const original = contractPrompt(12)
    for (const [lang, want] of [
      ['zh', ['**目标：** 修复 **问题**', '### 允许修改', '### 已有改动', '### 验收条件', '**模式：** implement']],
      ['en', ['**Objective:** 修复 **问题**', '### Allowed paths', '### Existing changes', '### Acceptance criteria', '**Mode:** implement']],
    ] as const) {
      language.value = lang
      const c = parseContract(original)!
      const got = contractMarkdown(c)
      for (const w of [...want, CONTRACT_PREFIX.trim(), '` file-11.go `', 'tests pass', '最终仅返回 JSON；格式：', '"status": "completed"']) {
        expect(got).toContain(w)
      }
      // Long path lists fold to their first items.
      const allowed = c.fields.find((f) => f.key === 'allowedPaths')!
      expect(foldable(allowed)).toBe(true)
      const folded = fieldMarkdown(allowed, FOLD_KEEP)
      expect(folded).toContain('file-4.go')
      expect(folded).not.toContain('file-5.go')
      expect(foldable(c.fields.find((f) => f.key === 'acceptanceCriteria')!)).toBe(false)
    }
  })

  test('leaves anything else alone and keeps unknown values exactly', () => {
    for (const s of ['normal **markdown**', '{"path":"a.go"}', '{"objective":"work","allowedPaths":[', '{"objective":"work"} garbage']) {
      expect(parseContract(s)).toBeNull()
    }
    const got = contractMarkdown(parseContract('{"objective":"work","unknown":{"n":90071992547409931234},"allowedPaths":[1,null,{"a":true}]}')!)
    for (const w of ['90071992547409931234', 'null', 'true', '### unknown']) expect(got).toContain(w)
  })

  test('splitContract takes out only a contract', () => {
    const items = [
      { id: 'u', role: 'user', text: contractPrompt(2) },
      { id: 'a', role: 'assistant', text: 'ok' },
    ]
    const split = splitContract(items)
    expect(split.contract).not.toBeNull()
    expect(split.id).toBe('u')
    expect(split.items.map((i) => i.id)).toEqual(['a'])
    const plain = [{ id: 'u', role: 'user', text: 'WORKER_CHILD_PROMPT 1' }]
    expect(splitContract(plain)).toEqual({ contract: null, id: '', items: plain })
  })
})

const REPORT =
  '{"status":"completed","summary":["恢复中间活动","保留 **Markdown**"],"changed_files":["a`.go"],"validation":[{"command":"go test ./...","result":"passed","details":"全部通过","custom":9007199254740993}],"acceptance":[{"criterion":"完整显示","result":"failed","evidence":"尚有问题"}],"findings":[{"severity":"P2","problem":"问题细节"}],"risks":["未进行真实终端验收"],"out_of_scope":["部署"],"recommended_next_action":["检查结果"],"unknown":{"number":900719925474099312345,"nested":[true,null]}}'

describe('report', () => {
  test('formats a report in both languages', () => {
    const values = ['completed', '- 恢复中间活动', 'go test ./...', 'passed', 'failed', '尚有问题', '未进行真实终端验收', '问题细节', '9007199254740993', '900719925474099312345', '"nested"']
    for (const [lang, labels] of [
      ['zh', ['**状态：** completed', '## 摘要', '## 验证', '## 验收', '## 风险', '## 改动文件', '## 发现', '## 范围外事项', '## 后续建议', '## 其他字段', '- **条件：** 完整显示']],
      ['en', ['**Status:** completed', '## Summary', '## Verification', '## Acceptance', '## Risks', '## Changed files', '## Findings', '## Out of scope', '## Next steps', '## Other fields', '- **Criterion:** 完整显示']],
    ] as const) {
      language.value = lang
      const got = reportMarkdown(REPORT)
      for (const w of [...labels, ...values]) expect(got).toContain(w)
      expect(reportMarkdown('```json\n' + REPORT + '\n```')).toBe(got)
    }
  })

  test('returns non-reports unchanged', () => {
    language.value = 'zh'
    for (const s of ['{"status":"completed"}', '{"x":1}', '[1,2]', '{"status":"completed","summary":[', REPORT + ' trailing', '# Normal Markdown', '```json\n{"path":"a.go"}\n```']) {
      expect(reportMarkdown(s)).toBe(s)
    }
    const odd = reportMarkdown('{"status":"custom","summary":[{"unexpected":42},null,7],"validation":[],"acceptance":[{}]}')
    for (const w of ['custom', 'unexpected', '42', 'null', '7', '{}']) expect(odd).toContain(w)
    expect(odd).not.toContain('## 验证')
  })

  test('compact spacing', () => {
    language.value = 'zh'
    const got = reportMarkdown(
      '{"status":"completed","summary":["first","second"],"validation":[{"command":"go test ./...","result":"passed"},{"command":"git diff --check","result":"passed"}],"acceptance":[{"criterion":"works","result":"passed","evidence":"verified"}]}',
    )
    expect(got).toContain('- first\n- second\n')
    for (const unwanted of ['\n\n\n', '---', '**结果：**\n', '**证据：**\n', '```']) expect(got).not.toContain(unwanted)
    expect(got).toContain('- **结果：** passed\n- **命令：**')
    expect(got).toContain('- **条件：** works\n- **结果：** passed\n- **证据：** verified')
    language.value = 'en'
    const multi = reportMarkdown('{"status":"completed","summary":[],"validation":[{"command":"first\\n\\nlast"}]}')
    expect(multi).toContain('```\nfirst\n\nlast\n```')
    expect(multi).toContain('**Command:**')
  })

  test('fences cannot be broken by the text', () => {
    expect(fenced('echo ``` then ```` end').startsWith('`````\n')).toBe(true)
  })

  test('only the last assistant reply, without changing the items', () => {
    const items = [
      { id: 'old', role: 'assistant', text: REPORT },
      { id: 'tool', role: 'tool', text: REPORT },
      { id: 'final', role: 'assistant', text: REPORT },
    ]
    const formatted = reportItems(items)
    expect(formatted[0].text).toBe(REPORT)
    expect(formatted[1].text).toBe(REPORT)
    expect(formatted[2].text).not.toBe(REPORT)
    expect(items[2].text).toBe(REPORT)
    items[2].text = 'Ordinary final reply'
    expect(reportItems(items)).toBe(items)
  })
})

describe('lossless JSON', () => {
  test('keeps big numbers and reports where the value ends', () => {
    const r = parseFirst('{"b":900719925474099312345,"a":[1.50,true]} tail')!
    expect(writeJSON(r.value)).toBe('{\n  "a": [\n    1.50,\n    true\n  ],\n  "b": 900719925474099312345\n}')
    expect(r.end).toBe(43)
    expect(parseFirst('{"a":')).toBeNull()
  })
})
