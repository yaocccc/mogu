import { describe, expect, it, vi } from 'vitest'
import type { Item, Working } from '@/protocol/types'
import { imageURL, displayImages } from '@/lib/images'
import { recordRun, runStatsFor, statsTarget } from './stats'
import { timeOf, workingParts, workingText } from '@/lib/working'
import { fenceLanguages } from '@/lib/highlight'
import { streamDelay } from '@/ui/markdownView'

const w = (over: Partial<Working> = {}): Working => ({
  active: false,
  present: true,
  started: '2026-01-01T00:00:00Z',
  ended: '2026-01-01T00:00:12Z',
  turn: 3,
  input: 4100,
  output: 650,
  ...over,
})

describe('working line', () => {
  it('formats run metrics like the terminal client', () => {
    expect(workingText(w(), timeOf(w().ended), true)).toBe('3 turns · ↑4.1k ↓650 · 54.2 TPS · 12s')
    expect(workingText(w(), timeOf(w().ended), false)).toBe('↑4.1k ↓650 · 12s')
    expect(workingText(w({ input: 0, output: 0, turn: 0 }), timeOf('2026-01-01T00:01:05Z'), true)).toBe('1 turn · 1m5s')
  })

  it('gives the same metrics as parts, for views that draw their own separators', () => {
    expect(workingParts(w(), timeOf(w().ended), true)).toEqual(['3 turns', '↑4.1k ↓650', '54.2 TPS', '12s'])
    expect(workingParts(w(), timeOf(w().ended), true).join(' · ')).toBe(workingText(w(), timeOf(w().ended), true))
  })

  it('treats the Go zero time as unknown', () => {
    expect(timeOf('0001-01-01T00:00:00Z')).toBe(0)
    expect(workingText(w({ started: '0001-01-01T00:00:00Z' }), Date.now(), false)).toBe('↑4.1k ↓650 · 0s')
  })

  it('records a settled run once, on its last reply', () => {
    const items: Item[] = [
      { id: 'u', role: 'user', text: 'q' },
      { id: 'a', role: 'assistant', text: 'x' },
      { id: 't', role: 'tool', toolName: 'read' },
      { id: 'b', role: 'assistant', text: '' },
    ]
    expect(statsTarget(items)).toBe('t')
    expect(recordRun('k1', w({ active: true }), items)).toBe(false)
    expect(recordRun('k1', w(), items)).toBe(true)
    expect(recordRun('k1', w(), items)).toBe(false)
    expect(runStatsFor('k1')?.get('t')).toBe('↑4.1k ↓650 · 12s')
    expect(recordRun('k2', w(), [{ id: 'u', role: 'user', text: 'q' }])).toBe(false)
  })
})

describe('images', () => {
  it('accepts only base64 png, jpeg, gif and webp', () => {
    expect(imageURL({ data: 'iVBORw0KGgo=', mimeType: 'image/png' })).toBe('data:image/png;base64,iVBORw0KGgo=')
    expect(imageURL({ data: 'AAAA', mimeType: 'IMAGE/JPEG' })).toBe('data:image/jpeg;base64,AAAA')
    expect(imageURL({ data: 'AAAA', mimeType: 'image/svg+xml' })).toBe('')
    expect(imageURL({ data: 'AAAA', mimeType: 'text/html' })).toBe('')
    expect(imageURL({ data: 'https://example.com/x.png', mimeType: 'image/png' })).toBe('')
    expect(imageURL({ data: 'AA"><script>', mimeType: 'image/png' })).toBe('')
    expect(imageURL({ data: '', mimeType: 'image/png' })).toBe('')
    expect(displayImages([{ data: 'AAAA', mimeType: 'image/gif' }, { data: 'x', mimeType: 'image/bmp' }]).map((i) => i.index)).toEqual([0])
  })

  it('caches data URLs per image object', () => {
    const img = { mimeType: 'image/png', data: 'iVBORw0KGgo=' }
    const replaceSpy = vi.spyOn(String.prototype, 'replace')
    try {
      const url = imageURL(img), calls = replaceSpy.mock.calls.length
      expect(imageURL(img)).toBe(url)
      expect(replaceSpy.mock.calls.length).toBe(calls)
    } finally {
      replaceSpy.mockRestore()
    }
  })
})

describe('streaming', () => {
  it('renders large streaming texts less often', () => {
    expect(streamDelay(100)).toBe(0)
    expect(streamDelay(5000)).toBeGreaterThan(0)
    expect(streamDelay(50_000)).toBeGreaterThan(streamDelay(5000))
  })

  it('finds fenced code languages', () => {
    expect(fenceLanguages('a\n```Elixir\nx\n```\n~~~ hs\ny\n~~~\n```\nplain\n```')).toEqual(['elixir', 'hs'])
    expect(fenceLanguages('no code')).toEqual([])
  })
})
