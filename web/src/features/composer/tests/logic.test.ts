import { describe, expect, it, vi } from 'vitest'
import { fileItems, fileRef, fileScope, filterFiles, fuzzyScore, mention, rankFiles, replaceRange, slashItems, slashQuery } from '../completion'
import { queued } from '../queue'
import { mergeDraft } from '@/stores/sessions'
import { codexFastLevels, fastRow, fastSuffix, isOnline, previewLevels, shownSettings, sortLevels } from '../models'
import { contextLevel, gitChanges, withLines } from '../status'
import { MAX_IMAGE_BYTES, dataURL, discardLegacyImageDatabase, readImage, sniffType, totalBytes } from '../images'

const png = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13])
const blob = (bytes: Uint8Array, name = 'x.png', type = 'image/png') => Object.assign(new Blob([bytes as BlobPart], { type }), { name })

describe('completion', () => {
  it('finds a mention at any caret position without throwing (the TUI once crashed here)', () => {
    const texts = ['', '@', 'a @b', 'a |@b'.replace('|', ''), '@src/x y', '中文 @文件', '👩‍💻@x', ' @ ', 'a@b']
    for (const text of texts) {
      for (let c = -2; c <= text.length + 2; c++) {
        expect(() => mention(text, c)).not.toThrow()
        const m = mention(text, c)
        if (m) {
          expect(text[m.start]).toBe('@')
          expect(m.start).toBeLessThan(Math.min(Math.max(c, 0), text.length))
        }
      }
      expect(() => mention(text, Number.NaN)).not.toThrow()
    }
    expect(mention('see @src/ma', 11)).toEqual({ start: 4, query: 'src/ma' })
    expect(mention('see @src/ma', 4)).toBeNull() // caret just before "@"
    expect(mention('a@b', 3)).toBeNull() // "@" inside a word is not a mention
    expect(mention('@', 1)).toEqual({ start: 0, query: '' })
  })

  it('completes a command name only while the caret is in the first word', () => {
    expect(slashQuery('/mo', 3)).toBe('mo')
    expect(slashQuery('/model x', 2)).toBe('model')
    expect(slashQuery('/model x', 7)).toBeNull()
    expect(slashQuery('hi /x', 5)).toBeNull()
    expect(slashQuery('/', 0)).toBeNull()
    expect(slashQuery('/', 1)).toBe('')
  })

  it('ranks commands: exact, prefix, substring, fuzzy; ties keep client commands first', () => {
    expect(fuzzyScore('model', 'model')).toBe(0)
    expect(fuzzyScore('model', 'mo')).toBeLessThan(fuzzyScore('demo', 'mo') as number)
    expect(fuzzyScore('demo', 'mo')).toBeLessThan(fuzzyScore('maxout', 'mo') as number)
    expect(fuzzyScore('compact', 'cpt')).not.toBe(false)
    expect(fuzzyScore('new', 'xyz')).toBe(false)
    const items = slashItems(
      [
        { name: 'new', description: 'New', source: 'mogu', runnable: true },
        { name: 'compact', description: 'Compact', args: '[instructions]', source: 'mogu' },
        { name: 'new', description: 'dup from Pi', source: 'extension' },
        { name: 'news', description: 'Pi command', source: 'prompt' },
      ],
      'new',
    )
    expect(items.map((i) => [i.label, i.source])).toEqual([
      ['/new', 'mogu'],
      ['/news', 'prompt'],
    ])
    expect(items[0]).toMatchObject({ insert: '/new ', runnable: true })
    expect(slashItems([{ name: 'compact', description: 'Compact', args: '[i]' }], '')[0].detail).toBe('[i]  Compact')
  })

  it('quotes file references with spaces or quotes; directories keep completing', () => {
    expect(fileRef('src/main.ts')).toBe('@src/main.ts ')
    expect(fileRef('src/')).toBe('@src/')
    expect(fileRef('my file.txt')).toBe('@"my file.txt" ')
    expect(fileRef('a"b\\c')).toBe('@"a\\"b\\\\c" ')
    const items = fileItems(['a.ts', 'dir/'], { file: 'file', dir: 'directory' })
    expect(items).toEqual([
      { insert: '@a.ts ', label: 'a.ts', detail: 'file', again: false },
      { insert: '@dir/', label: 'dir/', detail: 'directory', again: true },
    ])
    expect(replaceRange('see @sr more', 4, 7, '@src/ ')).toEqual({ text: 'see @src/  more', caret: 10 })
    expect(replaceRange('x', 5, 2, 'y')).toEqual({ text: 'xy', caret: 2 })
  })
})

describe('file completion scope', () => {
  it('uses the handle, else a draft directory, and never a saved session still opening', () => {
    expect(fileScope({ session: 'h1', file: '/s/a.jsonl', cwd: '/w' }, '/p')).toEqual({ session: 'h1' })
    expect(fileScope({ session: '', file: '', cwd: '/w' }, '/p')).toEqual({ session: '', cwd: '/w' })
    expect(fileScope({ session: '', file: '', cwd: '' }, '/p')).toEqual({ session: '', cwd: '/p' })
    expect(fileScope({ session: '', file: '', cwd: '' }, '')).toBeNull()
    expect(fileScope({ session: '', file: '/s/a.jsonl', cwd: '/w' }, '/p')).toBeNull()
    expect(fileScope({ session: '', logicalId: 'codex', file: '', cwd: '' }, '/p')).toBeNull()
    expect(fileScope({ session: '', logicalId: 'codex', file: '', cwd: '/w' }, '/p')).toBeNull()
    expect(fileScope({ session: 'h2', logicalId: 'codex', file: '', cwd: '/w' }, '/p')).toEqual({ session: 'h2' })
    expect(fileScope(null, '/p')).toBeNull()
  })
})

describe('queue', () => {
  it('puts queued messages before the draft, steering first', () => {
    expect(mergeDraft({ steering: ['s1'], followUp: ['f1', 'f2'] }, 'draft')).toBe('s1\n\nf1\n\nf2\n\ndraft')
    expect(mergeDraft({}, 'draft')).toBe('draft')
    expect(mergeDraft(null, '')).toBe('')
    expect(queued({ steering: ['a', ' '], followUp: ['b'] })).toEqual(['a', 'b'])
    expect(queued(null)).toEqual([])
  })
})

describe('models', () => {
  it('orders thinking levels from off to xhigh', () => {
    expect(sortLevels(['high', 'zeta', 'off', 'medium', 'alpha', 'high'])).toEqual(['off', 'medium', 'high', 'alpha', 'zeta'])
    expect(previewLevels([{ id: 'm', provider: 'p', levels: ['high', 'low'] }], { id: 'm', provider: 'p' })).toEqual(['low', 'high'])
    expect(previewLevels([], { id: 'm' })).toEqual(['off', 'minimal', 'low', 'medium', 'high', 'xhigh'])
  })

  it('treats only a ready, live session as online', () => {
    expect(isOnline({ session: 'h', phase: 'ready' }, 'live')).toBe(true)
    expect(isOnline({ session: 'h', phase: 'ready' }, 'cold')).toBe(false)
    expect(isOnline({ session: 'h', phase: 'subscribing' }, 'live')).toBe(false)
    expect(isOnline({ session: '', phase: 'draft' }, undefined)).toBe(false)
  })

  it('shows staged choices first, then the session, then the preview', () => {
    const preview = { current: { id: 'p1', provider: 'test' }, thinking: 'low' }
    expect(shownSettings(null, preview, {})).toEqual({ model: preview.current, thinking: 'low' })
    expect(shownSettings({ model: { id: 'm1', provider: 'x' }, thinking: 'high' }, preview, {})).toMatchObject({ model: { id: 'm1' }, thinking: 'high' })
    expect(shownSettings(null, preview, { provider: 'test', modelId: 's1', thinking: 'off' })).toMatchObject({ model: { id: 's1', provider: 'test' }, thinking: 'off' })
  })

  it('shows Fastmode only for openai-codex with known levels', () => {
    const daemonFast = { level: 'fast', levels: codexFastLevels }
    expect(fastRow({ provider: 'test' }, daemonFast, false, undefined)).toBeNull()
    expect(fastRow({ provider: 'openai-codex' }, null, false, undefined)).toBeNull()
    expect(fastRow({ provider: 'openai-codex' }, daemonFast, false, undefined)).toEqual({ value: 'fast', levels: codexFastLevels })
    // A running Pi reports its own mode; without the extension it has none.
    expect(fastRow({ provider: 'openai-codex' }, daemonFast, true, 'ultrafast')).toEqual({ value: 'ultrafast', levels: codexFastLevels })
    expect(fastRow({ provider: 'openai-codex' }, daemonFast, true, '')).toBeNull()
    expect(fastRow({ provider: 'openai-codex' }, { level: 'weird', levels: ['weird'] }, false, undefined)).toBeNull()
    expect(['normal', 'fast', 'ultrafast', 'x'].map(fastSuffix)).toEqual(['', 'x2.5', 'x8', ''])
  })
})

describe('images', () => {
  it('requests deletion of only the legacy image database without waiting for storage', () => {
    const request = { onerror: null as ((event: Event) => void) | null }
    const deleteDatabase = vi.fn(() => request)
    vi.stubGlobal('indexedDB', { deleteDatabase })
    try {
      expect(discardLegacyImageDatabase()).toBeUndefined()
      expect(deleteDatabase.mock.calls).toEqual([['mogu-input-images']])
      const event = new Event('error', { cancelable: true })
      request.onerror!(event)
      expect(event.defaultPrevented).toBe(true)
      deleteDatabase.mockImplementation(() => { throw new Error('Storage disabled') })
      expect(discardLegacyImageDatabase).not.toThrow()
    } finally { vi.unstubAllGlobals() }
  })

  it('trusts the file content, not its name or type', async () => {
    expect(sniffType(png)).toBe('image/png')
    expect(sniffType(new Uint8Array([0xff, 0xd8, 0xff, 0xe0]))).toBe('image/jpeg')
    expect(sniffType(new TextEncoder().encode('GIF89a...'))).toBe('image/gif')
    expect(sniffType(new TextEncoder().encode('RIFF\0\0\0\0WEBPVP8 '))).toBe('image/webp')
    expect(sniffType(new TextEncoder().encode('<svg onload=alert(1)>'))).toBe('')
    const bad = await readImage(blob(new TextEncoder().encode('<svg/>'), 'x.png', 'image/png'), 0)
    expect(bad).toEqual({ ok: false, reason: 'type' })
    const good = await readImage(blob(png), 0)
    expect(good.ok).toBe(true)
    if (good.ok) {
      expect(good.attachment).toMatchObject({ mimeType: 'image/png', size: png.length, name: 'x.png' })
      expect(atob(good.attachment.data).length).toBe(png.length)
      expect(dataURL(good.attachment)).toMatch(/^data:image\/png;base64,/)
      expect(totalBytes([good.attachment, good.attachment])).toBe(png.length * 2)
    }
    expect(dataURL({ data: 'x', mimeType: 'image/svg+xml' })).toBe('')
  })

  it('limits attachments to 8 MiB in total', async () => {
    expect(await readImage(blob(png), MAX_IMAGE_BYTES - 4)).toEqual({ ok: false, reason: 'size' })
    expect((await readImage(blob(png), MAX_IMAGE_BYTES - png.length)).ok).toBe(true)
  })
})

describe('status line', () => {
  it('colours the context usage only near the limit', () => {
    expect([0, 50, 74.9, 75, 89.9, 90, 100, NaN, undefined].map((v) => contextLevel(v as number))).toEqual(['ok', 'ok', 'ok', 'warning', 'warning', 'danger', 'danger', 'ok', 'ok'])
  })

  it('summarises Git changes, with line counts only when known', () => {
    expect(gitChanges(null)).toBeNull()
    expect(gitChanges({ branch: 'main' })).toBeNull()
    expect(gitChanges({ branch: 'main', modified: 2, untracked: 1 })).toEqual({ files: 3, added: 0, deleted: 0, known: false, lines: '' })
    expect(gitChanges({ branch: 'main', changedFiles: 2, addedLines: 9, deletedLines: 1, linesKnown: false })).toEqual({ files: 2, added: 0, deleted: 0, known: false, lines: '' })
    expect(gitChanges({ branch: 'main', changedFiles: 2, addedLines: 9, deletedLines: 1, linesKnown: true })).toEqual({ files: 2, added: 9, deleted: 1, known: true, lines: '+9 −1' })
    expect(gitChanges({ branch: 'main', untracked: 1, linesKnown: true })).toEqual({ files: 1, added: 0, deleted: 0, known: true, lines: '' })
    expect(gitChanges({ branch: 'main', modified: 1, deletedLines: 3, linesKnown: true })?.lines).toBe('−3')
  })

  it('takes fs.git line counts only for the same branch and when known', () => {
    const files = gitChanges({ branch: 'main', modified: 2 })
    expect(withLines(files, { branch: 'main', addedLines: 5, deletedLines: 0, linesKnown: true }, 'main')).toEqual({ files: 2, added: 5, deleted: 0, known: true, lines: '+5' })
    const zero = withLines(files, { branch: 'main', linesKnown: true }, 'main')
    expect(zero).toEqual({ files: 2, added: 0, deleted: 0, known: true, lines: '' })
    expect(withLines(zero, { branch: 'main', addedLines: 5, linesKnown: true }, 'main')).toBe(zero)
    expect(withLines(files, { branch: 'dev', addedLines: 5, linesKnown: true }, 'main')).toBe(files)
    expect(withLines(files, { branch: 'main', addedLines: 5, linesKnown: false }, 'main')).toBe(files)
    expect(withLines(null, { branch: 'main', addedLines: 5, linesKnown: true }, 'main')).toBeNull()
  })
})

describe('filterFiles', () => {
  it('matches like fs.files: case-insensitive substring, directories without "/", in order', () => {
    expect(filterFiles(['b/Ab.ts', 'ab/', 'x', 'cAB'], 'ab')).toEqual(['b/Ab.ts', 'ab/', 'cAB'])
    expect(filterFiles(['ab/'], 'ab/')).toEqual([])
    expect(filterFiles(['a', 'b'], '')).toEqual(['a', 'b'])
  })
})

// Same cases as internal/filematch/filematch_test.go: both sides must rank alike.
describe('rankFiles', () => {
  it('matches in order, case-insensitively, file names first', () => {
    const files = ['src/gitn/', 'internal/gitignore.go', '.gitignore', 'go.mod', 'docs/指南.md']
    const cases: [string, string[]][] = [
      ['', files],
      ['gitn', ['src/gitn/', '.gitignore', 'internal/gitignore.go']],
      ['GITN', ['src/gitn/', '.gitignore', 'internal/gitignore.go']],
      ['指南', ['docs/指南.md']],
      ['dz', []],
      ['d指', ['docs/指南.md']],
      ['src/gitn/', []],
      ['src/g', ['src/gitn/']],
      ['intgo', ['internal/gitignore.go']],
    ]
    for (const [q, want] of cases) expect(rankFiles(files, q), q).toEqual(want)
  })

  it('orders tiers, then span, length and code points', () => {
    const files = ['x/ab/c', 'ab/x', 'a_x_b', 'a_b', 'x/zab', 'x/abz', 'y/ab', 'ab', 'a/x/b/q']
    expect(rankFiles(files, 'ab')).toEqual(['ab', 'y/ab', 'x/abz', 'x/zab', 'a_b', 'a_x_b', 'ab/x', 'x/ab/c', 'a/x/b/q'])
    expect(rankFiles(['ab/', 'Ab', 'aab'], 'a')).toEqual(['Ab', 'ab/', 'aab'])
    // Code point order, not UTF-16: an astral character sorts after U+FF5E.
    expect(rankFiles(['a😀', 'a～'], 'a')).toEqual(['a～', 'a😀'])
    expect(rankFiles(['İX'], 'ix')).toEqual(['İX'])
  })

  it('narrowing an answer equals asking anew, without changing the input', () => {
    const files = ['.gitignore', 'go.mod', 'src/gitn/', 'Git/NOTES.md', 'a/g/i/t/n', 'tig', 'internal/gitignore.go']
    for (const q of ['gitn', 'gn', 'src/g', 'ign'])
      for (let i = 1; i < q.length; i++) expect(rankFiles(rankFiles(files, q.slice(0, i)), q)).toEqual(rankFiles(files, q))
    expect(files[0]).toBe('.gitignore')
  })
})
