/**
 * The color themes. Each id has a palette in palettes.ts
 * ([data-palette='<id>'] defining every --mg-* token); tests/themes.test.ts
 * keeps the two in step. "light" and "dark" are Mogu's own palettes, shown
 * as Mogu Light and Mogu Dark; the rest follow well-known editor themes,
 * with some colors adjusted for contrast. Names are proper names and stay
 * untranslated.
 */
export interface ThemeInfo {
  id: string
  /** English and Chinese names (the same for proper names). */
  name: readonly [en: string, zh: string]
  dark: boolean
}

const theme = (id: string, name: string, dark: boolean): ThemeInfo => ({ id, name: [name, name], dark })

export const THEMES: readonly ThemeInfo[] = [
  theme('light', 'Mogu Light', false),
  theme('dark', 'Mogu Dark', true),
  theme('github-light', 'GitHub Light', false),
  theme('catppuccin-latte', 'Catppuccin Latte', false),
  theme('solarized-light', 'Solarized Light', false),
  theme('gruvbox-light', 'Gruvbox Light', false),
  theme('rose-pine-dawn', 'Rosé Pine Dawn', false),
  theme('tokyo-night', 'Tokyo Night', true),
  theme('catppuccin-mocha', 'Catppuccin Mocha', true),
  theme('one-dark', 'One Dark', true),
  theme('github-dark', 'GitHub Dark', true),
  theme('dracula', 'Dracula', true),
  theme('nord', 'Nord', true),
  theme('gruvbox-dark', 'Gruvbox Dark', true),
  theme('solarized-dark', 'Solarized Dark', true),
  theme('rose-pine', 'Rosé Pine', true),
]

/** A concrete theme id (a key of THEMES). */
export type ThemeId = string

const byId = new Map(THEMES.map((t) => [t.id, t]))

export function themeInfo(id: string): ThemeInfo | undefined {
  return byId.get(id)
}

export function isThemeId(v: unknown): v is ThemeId {
  return typeof v === 'string' && byId.has(v)
}

/**
 * findTheme accepts an id or a name in any case, with spaces, underscores
 * or accents ("Tokyo Night", "rose_pine", "Rosé Pine", "浅色").
 */
export function findTheme(text: string): ThemeInfo | undefined {
  const key = (s: string) =>
    s
      .normalize('NFD')
      .replace(/[\u0300-\u036f]/g, '')
      .trim()
      .toLowerCase()
      .replace(/[\s_]+/g, '-')
  const k = key(text)
  if (!k) return undefined
  // /theme also takes the plain words for Mogu's own two palettes.
  const id = ({ 浅色: 'light', 深色: 'dark' } as Record<string, string>)[k] ?? k
  return THEMES.find((t) => t.id === id || key(t.name[0]) === k || key(t.name[1]) === k)
}
