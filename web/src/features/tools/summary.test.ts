// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { headPreview, outputPreview } from './summary'

describe('tool previews', () => {
  it('keeps short lines and counts hidden ones', () => {
    expect(outputPreview('a\nb\nc\n', 2)).toEqual({ text: 'b\nc', total: 3, hidden: 1 })
    expect(headPreview('a\nb\nc', 2)).toEqual({ text: 'a\nb', total: 3, hidden: 1 })
    expect(headPreview('  \n')).toEqual({ text: '', total: 0, hidden: 0 })
    expect(headPreview('  a  \n  b\t \r\n')).toEqual({ text: '  a  \n  b', total: 2, hidden: 0 })
  })

  it('cuts a long line at a code point: a head keeps its start, a tail its end', () => {
    const smile = '\u{1F600}'
    const line = smile.repeat(20000)
    const head = headPreview('top\n' + line + '\nnext', 2)
    expect(head.hidden).toBe(1)
    const [first, second] = head.text.split('\n')
    expect(first).toBe('top')
    expect(second.endsWith('…')).toBe(true)
    expect(second.slice(0, -1)).toMatch(/^(\u{1F600})+$/u)
    expect(second.length).toBeLessThan(line.length / 2)
    const tail = outputPreview('x'.repeat(1 << 20) + 'END' + smile, 6)
    expect(tail.text.startsWith('…x')).toBe(true)
    expect(tail.text.endsWith('END' + smile)).toBe(true)
    expect(tail.text.length).toBeLessThan(9000)
    expect(tail).toMatchObject({ total: 1, hidden: 0 })
    for (const s of [head.text, tail.text, outputPreview('a' + line).text]) expect(s).not.toMatch(/[\uD800-\uDFFF]/u)
  })
})
