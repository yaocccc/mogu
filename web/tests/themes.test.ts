// @vitest-environment node
// @vitest-environment node
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { withPalettes } from '@/styles/palettes'
import { THEMES, findTheme } from '@/styles/themes'

// Test the CSS emitted by the build. Every theme in themes.ts has
// one palette block that defines every token, and its text is readable on
// its backgrounds (WCAG contrast: body text 4.5:1, secondary text 3:1).

const STYLES = join(__dirname, '..', 'src', 'styles')
const css = (
  readFileSync(join(STYLES, 'theme.css'), 'utf8') + withPalettes(readFileSync(join(STYLES, 'main.css'), 'utf8'))
).replace(/@import [^;]+;/g, '').replace(/\/\*[\s\S]*?\*\//g, '')

const TOKENS = [
  'bg', 'panel', 'surface', 'elevated', 'line', 'line-strong', 'fg', 'muted', 'dim',
  'accent', 'accent-soft', 'on-accent', 'danger', 'danger-soft', 'warning', 'warning-soft',
  'success', 'success-soft', 'task-check', 'code', 'user', 'hover', 'selected', 'shadow',
  'hl-keyword', 'hl-string', 'hl-number', 'hl-title', 'hl-type', 'hl-comment',
]
/** Reset these on every palette so previews never inherit the page's style. */
const SHARED = [
  'scroll', 'selected-fg', 'focus', 'meter', 'meter-track', 'log',
  'button-radius', 'control-radius', 'card-radius', 'bubble-radius', 'tool-radius', 'composer-radius',
  'sidebar', 'current-mark', 'frame', 'tile', 'composer', 'shadow-soft',
]
/** Layout variables (not colors), declared once on :root. */
const LAYOUT = ['column', 'header-inset', 'transcript-gutter', 'viewport-height', 'viewport-top']

type Block = { selector: string; decls: Record<string, string> }

/** blocks lists the rule blocks with declarations (nested @media flattened). */
function blocks(text: string): Block[] {
  const out: Block[] = []
  const re = /([^{}]+)\{([^{}]*)\}/g
  for (const m of text.matchAll(re)) {
    const selector = m[1].trim().replace(/^@media[^{]*\{\s*/, '').replace(/\s+/g, ' ')
    const decls: Record<string, string> = {}
    for (const d of m[2].split(';')) {
      const i = d.indexOf(':')
      if (i > 0) decls[d.slice(0, i).trim()] = d.slice(i + 1).trim()
    }
    out.push({ selector, decls })
  }
  return out
}

const all = blocks(css)
// Style families also match data-palette, but only the color blocks set color-scheme.
const colors = all.filter((b) => b.decls['color-scheme'])
const palette = (id: string) => colors.find((b) => b.selector.split(',').map((s) => s.trim()).includes(`[data-palette='${id}']`))

function rgb(color: string): [number, number, number] | null {
  const hex = /^#([0-9a-f]{6})$/i.exec(color)
  if (hex) return [0, 2, 4].map((i) => parseInt(hex[1].slice(i, i + 2), 16)) as [number, number, number]
  return null
}
function luminance([r, g, b]: [number, number, number]): number {
  const f = (v: number) => {
    v /= 255
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b)
}
function contrast(a: string, b: string): number {
  const x = rgb(a)
  const y = rgb(b)
  if (!x || !y) throw new Error(`not a solid color: ${a} / ${b}`)
  const [hi, lo] = [luminance(x), luminance(y)].sort((p, q) => q - p)
  return (hi + 0.05) / (lo + 0.05)
}

describe('themes', () => {
  it('has a registry of at least 16 themes with unique ids, light and dark', () => {
    const ids = THEMES.map((t) => t.id)
    expect(new Set(ids).size).toBe(ids.length)
    expect(ids.length).toBeGreaterThanOrEqual(16)
    expect(ids).toContain('light')
    expect(ids).toContain('dark')
    expect(THEMES.filter((t) => t.dark).length).toBeGreaterThanOrEqual(5)
    expect(THEMES.filter((t) => !t.dark).length).toBeGreaterThanOrEqual(5)
  })

  it('has exactly one complete palette block per theme, and no other', () => {
    const declared = new Set<string>()
    for (const b of all) for (const m of b.selector.matchAll(/\[data-palette='([^']+)'\]/g)) declared.add(m[1])
    expect([...declared].sort()).toEqual(THEMES.map((t) => t.id).sort())
    for (const t of THEMES) {
      const b = palette(t.id)
      expect(b, t.id).toBeDefined()
      const missing = TOKENS.filter((k) => !b!.decls['--mg-' + k])
      expect(missing, t.id).toEqual([])
      const extra = Object.keys(b!.decls).filter((k) => k.startsWith('--mg-') && !TOKENS.includes(k.slice(5)))
      expect(extra, t.id).toEqual([])
      expect(b!.decls['color-scheme'], t.id).toBe(t.dark ? 'dark' : 'light')
    }
    // :root (no palette yet) is Light, and follows a dark OS with Dark's values.
    expect(palette('light')!.selector.startsWith(':root')).toBe(true)
    const fallback = all.find((b) => b.selector === ':root:not([data-palette])')
    expect(fallback?.decls).toEqual(palette('dark')!.decls)
    const shared = all.find((b) => b.selector === ':root, [data-palette]')
    for (const k of SHARED) expect(shared?.decls['--mg-' + k], k).toBeTruthy()
    const layout = all.find((b) => b.selector === ':root')
    for (const k of LAYOUT) expect(layout?.decls['--mg-' + k], k).toBeTruthy()
  })

  it('keeps text readable on every background of every theme', () => {
    const failures: string[] = []
    const need = (id: string, what: string, fg: string, bg: string, min: number) => {
      const c = contrast(fg, bg)
      if (c < min) failures.push(`${id}: ${what} ${fg} on ${bg} = ${c.toFixed(2)} (< ${min})`)
    }
    for (const t of THEMES) {
      const v = (k: string) => palette(t.id)!.decls['--mg-' + k]
      const backs = ['bg', 'panel', 'surface', 'elevated', 'code']
      for (const b of [...backs, 'user']) need(t.id, 'fg', v('fg'), v(b), 4.5)
      for (const b of backs) for (const k of ['muted', 'dim', 'accent', 'danger', 'warning', 'success', 'task-check']) need(t.id, k, v(k), v(b), 3)
      const [red, green, blue] = rgb(v('task-check'))!
      expect(green, t.id).toBeGreaterThan(Math.max(red, blue))
      need(t.id, 'on-accent', v('on-accent'), v('accent'), 4.5)
      for (const k of ['keyword', 'string', 'number', 'title', 'type']) need(t.id, 'hl-' + k, v('hl-' + k), v('code'), 4.5)
      need(t.id, 'hl-comment', v('hl-comment'), v('code'), 3)
    }
    expect(failures).toEqual([])
  })

  it('keeps the user bubble and selection in the accent family of each theme', () => {
    const hue = ([r, g, b]: [number, number, number]) => {
      const max = Math.max(r, g, b)
      const min = Math.min(r, g, b)
      if (max === min) return null
      const d = max - min
      const h = max === r ? ((g - b) / d) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4
      return (h * 60 + 360) % 360
    }
    const off: string[] = []
    for (const t of THEMES) {
      const v = (k: string) => palette(t.id)!.decls['--mg-' + k]
      const accent = rgb(v('accent'))!
      const bg = rgb(v('bg'))!
      const user = rgb(v('user'))!
      // The bubble is the accent washed into the background: removing the
      // background leaves (about) the accent's hue.
      const lifted = user.map((c, i) => c - bg[i] * 0.85) as [number, number, number]
      const a = hue(accent)
      const u = hue(lifted.map((c) => Math.max(0, c)) as [number, number, number])
      if (a !== null && u !== null && Math.min(Math.abs(a - u), 360 - Math.abs(a - u)) > 25) off.push(`${t.id}: user hue ${u.toFixed(0)} vs accent ${a.toFixed(0)}`)
      // Selection is a translucent overlay, never an opaque block of color.
      if (!/^rgb\(\d+ \d+ \d+ \/ 0\.\d+\)$/.test(v('selected'))) off.push(`${t.id}: selected ${v('selected')}`)
    }
    expect(off).toEqual([])
  })

  it('leaves no --mg-* variable used in src undefined', () => {
    const defined = new Set([...TOKENS, ...SHARED, ...LAYOUT])
    // Component-local variables can also be declared inside nested media rules.
    for (const m of css.matchAll(/^\s*--mg-([a-z0-9-]+)\s*:\s*[^;\s]/gm)) defined.add(m[1])
    const used = new Map<string, string>()
    const walk = (dir: string) => {
      for (const name of readdirSync(dir)) {
        const path = join(dir, name)
        if (statSync(path).isDirectory()) walk(path)
        else if (/\.(vue|ts|css)$/.test(name)) for (const m of readFileSync(path, 'utf8').matchAll(/var\(--mg-([a-z0-9-]+)/g)) used.set(m[1], path)
      }
    }
    walk(join(__dirname, '..', 'src'))
    const undefinedVars = [...used].filter(([k]) => !defined.has(k)).map(([k, p]) => `--mg-${k} (${p})`)
    expect(undefinedVars).toEqual([])
  })

  it('finds themes by id or name', () => {
    expect(findTheme('Tokyo Night')?.id).toBe('tokyo-night')
    expect(findTheme('rose_pine')?.id).toBe('rose-pine')
    expect(findTheme('Rosé Pine Dawn')?.id).toBe('rose-pine-dawn')
    expect(findTheme('深色')?.id).toBe('dark')
    expect(findTheme('LIGHT')?.id).toBe('light')
    expect(findTheme('mogu dark')?.id).toBe('dark')
    expect(THEMES.map((t) => t.name[0]).filter((n) => n === 'Light' || n === 'Dark')).toEqual([])
    expect(findTheme('nope')).toBeUndefined()
    expect(findTheme('  ')).toBeUndefined()
  })
})
