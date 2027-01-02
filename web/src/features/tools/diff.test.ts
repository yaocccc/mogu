// @vitest-environment node
import { describe, expect, it } from 'vitest'
import type { Item } from '@/protocol/types'
import { changeOf, lineDiff, parseDiff, trimContext } from './diff'
import { codemodeCalls, codemodeOutput, editPairs, readSource, toolStatus } from './util'
import { languageForPath } from '@/lib/highlight'

const kinds = (rows: { kind: string; text: string }[]) => rows.map((r) => r.kind + r.text)

describe('parseDiff', () => {
  it("reads Pi's numbered diff", () => {
    const rows = parseDiff(' 11 before\n-12 old value\n+12 new value\n+13 extra\n    ...\n 40 after')
    expect(kinds(rows)).toEqual([' before', '-old value', '+new value', '+extra', '@…', ' after'])
    expect(rows[1].old).toBe(12)
    expect(rows[2].new).toBe(12)
    expect(rows[3].new).toBe(13)
    expect(rows[0].old).toBe(11)
  })

  it('reads unified diffs with hunk numbers', () => {
    const rows = parseDiff('diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -10,2 +10,3 @@\n-old\n+new\n+more\n context\n-- marker')
    expect(kinds(rows)).toEqual(['@@@ -10,2 +10,3 @@', '-old', '+new', '+more', ' context', '-- marker'])
    expect([rows[1].old, rows[2].new, rows[3].new, rows[4].old, rows[4].new]).toEqual([10, 10, 11, 11, 12])
  })
})

describe('lineDiff', () => {
  it('keeps common lines as context', () => {
    expect(kinds(lineDiff('a\nb\nc\nd', 'a\nB\nc\nd\ne'))).toEqual([' a', '-b', '+B', ' c', ' d', '+e'])
  })

  it('handles empty sides', () => {
    expect(kinds(lineDiff('', 'x\ny'))).toEqual(['+x', '+y'])
    expect(kinds(lineDiff('x\n', ''))).toEqual(['-x'])
  })

  it('folds long unchanged runs', () => {
    const old = Array.from({ length: 20 }, (_, i) => 'l' + i).join('\n')
    const rows = trimContext(lineDiff(old, old.replace('l10', 'L10')), 2)
    expect(kinds(rows)).toEqual(['@…', ' l8', ' l9', '-l10', '+L10', ' l11', ' l12', '@…'])
  })

  it('orders removals before additions on duplicate lines', () => {
    expect(kinds(lineDiff('a\nb\na\nc', 'a\nx\na\nb\nc'))).toEqual([' a', '-b', '+x', ' a', '+b', ' c'])
  })
})

describe('changeOf', () => {
  const edit = (args: unknown, details?: unknown): Item => ({ id: 't', role: 'tool', toolName: 'edit', arguments: args as Item['arguments'], details: details as Item['details'] })

  it('prefers the recorded diff', () => {
    const c = changeOf(edit({ path: 'a.go', oldText: 'x', newText: 'y' }, { diff: '-1 old\n+1 new' }))!
    expect(c.recorded).toBe(true)
    expect(kinds(c.rows)).toEqual(['-old', '+new'])
    expect([c.added, c.removed]).toEqual([1, 1])
  })

  it('builds a preview from oldText/newText and edits[]', () => {
    const c = changeOf(edit({ path: 'a.go', edits: [{ oldText: 'a\nb', newText: 'a\nc' }, { oldText: 'z', newText: '' }] }))!
    expect(c.recorded).toBe(false)
    expect(kinds(c.rows)).toEqual([' a', '-b', '+c', '@…', '-z'])
    expect([c.added, c.removed]).toEqual([1, 2])
    // Arguments still streaming as JSON text.
    expect(changeOf(edit('{"path":"a","oldText":"1","newText":"2"}'))!.rows.length).toBe(2)
    expect(changeOf(edit({ path: 'a' }))).toBeNull()
  })

  it('shows a write as added lines', () => {
    const c = changeOf({ id: 'w', role: 'tool', toolName: 'write', arguments: { path: 'n.txt', content: 'one\ntwo\n' } })!
    expect(kinds(c.rows)).toEqual(['+one', '+two'])
    expect(c.rows[1].new).toBe(2)
  })
})

describe('tool data', () => {
  it('has four states', () => {
    expect(toolStatus({ id: 'a', role: 'tool', running: true })).toBe('running')
    expect(toolStatus({ id: 'a', role: 'tool', running: true, error: true })).toBe('error')
    expect(toolStatus({ id: 'a', role: 'tool', hasResult: true })).toBe('done')
    expect(toolStatus({ id: 'a', role: 'tool' })).toBe('interrupted')
  })

  it('reads edits in either shape', () => {
    expect(editPairs({ edits: '[{"oldText":"a","newText":"b"}]' })).toEqual([{ oldText: 'a', newText: 'b' }])
    expect(editPairs({ old_string: 'a', new_string: 'b' })).toEqual([{ oldText: 'a', newText: 'b' }])
  })

  it('splits the read note', () => {
    expect(readSource('a\nb\n\n[Showing lines 1-2 of 9. Use offset=3 to continue.]', {})).toEqual({ source: 'a\nb', note: '[Showing lines 1-2 of 9. Use offset=3 to continue.]' })
    expect(readSource('abc\nmore', { truncation: { content: 'abc' } })).toEqual({ source: 'abc', note: 'more' })
    expect(readSource('plain [x]', {})).toEqual({ source: 'plain [x]', note: '' })
    expect(readSource('a[b]\n\n[part] [MORE]\t\r\n', {})).toEqual({ source: 'a[b]', note: '[part] [MORE]' })
    expect(readSource('src[offset=4]\u00a0', {})).toEqual({ source: 'src', note: '[offset=4]' })
    for (const text of ['\n[more]', '[x][more]', 'a[lines]\n[b]', 'a\n[more] tail']) {
      expect(readSource(text, {})).toEqual({ source: text, note: '' })
    }
  })

  it('reads codemode output and calls', () => {
    expect(codemodeOutput('Script completed\nWall time 1.5 seconds\nOutput:\nhello')).toEqual({ status: 'completed', seconds: '1.5', output: 'hello' })
    expect(codemodeOutput('just text').output).toBe('just text')
    expect(codemodeCalls({ calls: [{ name: 'read', args: { path: 'x' }, status: 'done', durationMs: 12 }] })).toEqual([
      { name: 'read', args: '{"path":"x"}', status: 'done', error: '', durationMs: 12 },
    ])
  })

  it('guesses languages from paths', () => {
    expect(languageForPath('src/app.tsx')).toBe('typescript')
    expect(languageForPath('/x/Dockerfile.dev')).toBe('dockerfile')
    expect(languageForPath('Makefile')).toBe('makefile')
    expect(languageForPath('README')).toBe('')
    expect(languageForPath('lib/x.ex')).toBe('elixir')
  })
})
