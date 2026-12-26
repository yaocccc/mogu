// @vitest-environment node
import { describe, expect, it } from 'vitest'
import type { SessionInfo, SessionSummary } from '@/protocol/types'
import {
  dirCandidates,
  keepHighlight,
  mergeRecents,
  projectIndex,
  stateOf,
  threadRows,
  unsavedLive,
  visibleBars,
} from './history'

const sum = (file: string, over: Partial<SessionSummary> = {}): SessionSummary => ({ file, nativeId: 'n' + file, cwd: '/p', modified: 1, ...over })
const live = (session: string, file: string, status: SessionInfo['status'], over: Partial<SessionInfo> = {}): SessionInfo => ({
  session,
  nativeId: '',
  file,
  name: '',
  title: '',
  cwd: '/p',
  phase: 'live',
  status,
  modified: 0,
  ...over,
})

describe('RECENTS threads', () => {
  it('puts forks under their parent, keeps the daemon order and caps the indent', () => {
    const list = [
      sum('/s/c.jsonl', { parentFile: '/s/a.jsonl' }),
      sum('/s/b.jsonl'),
      sum('/s/a.jsonl'),
      sum('/s/d.jsonl', { parentFile: '/s/c.jsonl' }),
      sum('/s/orphan.jsonl', { parentFile: '/gone.jsonl' }),
    ]
    const rows = threadRows(list, [])
    expect(rows.map((r) => [r.summary.file, r.depth])).toEqual([
      ['/s/b.jsonl', 0],
      ['/s/a.jsonl', 0],
      ['/s/c.jsonl', 1],
      ['/s/d.jsonl', 2],
      ['/s/orphan.jsonl', 0],
    ])
    // A long chain stops indenting at 4; a cycle never loses a row.
    const chain = Array.from({ length: 7 }, (_, i) => sum(`/c${i}`, i ? { parentFile: `/c${i - 1}` } : {}))
    expect(threadRows(chain, []).map((r) => r.depth)).toEqual([0, 1, 2, 3, 4, 4, 4])
    const cycle = [sum('/x', { parentFile: '/y' }), sum('/y', { parentFile: '/x' })]
    expect(threadRows(cycle, []).map((r) => r.summary.file).sort()).toEqual(['/x', '/y'])
  })

  it('merges running state from sessions.live over the listed status', () => {
    const list = [sum('/a', { status: 'idle' }), sum('/b', { status: 'working' }), sum('/c'), sum('/d')]
    const rows = threadRows(list, [live('h1', '/a', 'working'), live('h2', '/b', 'idle'), live('h3', '/c', 'waiting')])
    expect(rows.map((r) => [r.summary.file, r.state, r.session])).toEqual([
      ['/a', 'working', 'h1'],
      ['/b', '', 'h2'], // live says idle now: no marker
      ['/c', 'waiting', 'h3'],
      ['/d', '', ''],
    ])
    expect(stateOf('idle', 1)).toBe('waiting') // an open dialog means waiting
    expect(stateOf('error')).toBe('')
  })

  it('lists only the project: views are matched onto its rows, never added', () => {
    const rows = threadRows([sum('/s/b.jsonl'), sum('/s/a.jsonl'), sum('/s/c.jsonl', { parentFile: '/s/a.jsonl' })], [live('h9', '/s/c.jsonl', 'working')])
    const tabs = [
      { id: 't1', session: 'h1', file: '/s/a.jsonl' }, // saved, in history
      { id: 't3', session: 'h9', file: '' }, // matched by handle (snapshot not loaded yet)
      { id: 't4', session: 'h4', file: '/other/x.jsonl' }, // another project: not in RECENTS
      { id: 't5', session: 'h5', file: '/s/a.jsonl' }, // a second view of one file: not added
      { id: 't7', session: 'h7', file: '' }, // this page's unsaved run of the project
    ]
    const fresh = [live('h7', '', 'working', { title: 'Unsaved run' }), live('h1', '', 'idle'), live('h7', '', 'working')]
    const out = mergeRecents(tabs, rows, fresh)
    expect(out.map((e) => [e.key, e.tab, e.row?.depth ?? null])).toEqual([
      ['live:h7', 't7', null], // the project's unsaved run, once, matched to its view
      ['file:/s/b.jsonl', '', 0],
      ['file:/s/a.jsonl', 't1', 0], // the view takes its history row
      ['file:/s/c.jsonl', 't3', 1],
    ])
    const keys = out.map((e) => e.key)
    expect(new Set(keys).size).toBe(keys.length)
  })

  it('lists running sessions without a file in the same directory only', () => {
    const l = [live('h1', '', 'working', { cwd: '/p/' }), live('h2', '/f', 'working'), live('h3', '', 'idle', { cwd: '/other' })]
    expect(unsavedLive(l, '/p').map((x) => x.session)).toEqual(['h1'])
  })

  it('keeps a reserved logical ID unsaved until the live session has an owner', () => {
    const draft = live('draft', '', 'working', { logicalId: 'reserved', nativeId: 'allocated' })
    const saved = live('saved', '', 'idle', { logicalId: 'published', source: 'other', availability: 'available' })
    const native = live('native', '', 'waiting', { logicalId: 'owned', nativeDelete: true })
    expect(unsavedLive([draft, saved, native], '/p')).toEqual([draft])
  })
})

describe('projects', () => {
  it('keeps the highlighted project by name and directory when the list reorders', () => {
    const a = { name: 'A', cwd: '/a' }
    const b = { name: 'B', cwd: '/b' }
    const c = { name: 'C', cwd: '/c' }
    expect(keepHighlight([c, a, b], b, 0)).toBe(2)
    // Same name in another directory is another project.
    expect(projectIndex([{ name: 'B', cwd: '/x' }], b)).toBe(-1)
    // Gone: the same position, clamped.
    expect(keepHighlight([a], b, 3)).toBe(0)
    expect(keepHighlight([], b, 3)).toBe(0)
  })

  it('completes typed paths from fs.dirs, hiding dot directories', () => {
    expect(dirCandidates('~/co', '/home/u', ['code', 'conf'], '/home/u')).toEqual(['~/code/', '~/conf/'])
    expect(dirCandidates('/srv/', '/srv', ['.git', 'app'])).toEqual(['/srv/app/'])
    expect(dirCandidates('/srv/.c', '/srv', ['.cache'])).toEqual(['/srv/.cache/'])
    expect(dirCandidates('/', '/', ['etc'])).toEqual(['/etc/'])
  })
})

it('drops both the stale status and handle once the live list is authoritative', () => {
  const list = [sum('/a', { session: 'h', status: 'working' })]
  for (const [snapshot, state, handle] of [
    [null, 'working', 'h'], [[live('h', '/a', 'working')], 'working', 'h'],
    [[live('h', '/a', 'idle')], '', 'h'], [[], '', ''],
  ] as const) {
    const [row] = threadRows(list, snapshot && [...snapshot])
    expect([row.state, row.session]).toEqual([state, handle])
  }
})

describe('sidebar footer width math', () => {
  it('fits inline (<3) and stacked (3+) footer quota items beside the daemon name and folds overflow into +N', () => {
    expect(visibleBars(0, 288)).toBe(0)
    expect(visibleBars(1, 211)).toBe(1) // inline: 1 item fits narrow sidebar
    expect(visibleBars(2, 211)).toBe(2) // inline: 2 items fit 220px sidebar
    expect(visibleBars(2, 288)).toBe(2) // inline: 2 items fit 288px sidebar
    expect(visibleBars(2, 100)).toBe(0) // ultra-narrow: only "+2"
    expect(visibleBars(3, 211)).toBe(3) // 220px sidebar fits 3 stacked items
    expect(visibleBars(4, 211)).toBe(2) // narrow sidebar folds to 2 + "+2"
    expect(visibleBars(3, 240)).toBe(3) // 320px phone drawer fits 3 items
    expect(visibleBars(5, 288)).toBe(5) // 288px sidebar fits 5 items
    expect(visibleBars(8, 288)).toBe(4) // 4 items plus "+4"
    expect(visibleBars(8, 279)).toBe(3) // default 288px sidebar (279px inner footer) shows 3 items plus "+5" to keep daemon name legible
    expect(visibleBars(8, 411)).toBe(8) // wide sidebar shows all 8 items
    expect(visibleBars(4, 100)).toBe(0) // only "+4"
  })
})
