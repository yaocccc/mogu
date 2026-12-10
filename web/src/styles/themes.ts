/**
 * The color themes. Each id has a palette block in theme.css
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

export const THEMES: readonly ThemeInfo[] = [
  { id: 'light', name: ['Mogu Light', 'Mogu Light'], dark: false },
  { id: 'dark', name: ['Mogu Dark', 'Mogu Dark'], dark: true },
  { id: 'github-light', name: ['GitHub Light', 'GitHub Light'], dark: false },
  { id: 'catppuccin-latte', name: ['Catppuccin Latte', 'Catppuccin Latte'], dark: false },
  { id: 'solarized-light', name: ['Solarized Light', 'Solarized Light'], dark: false },
  { id: 'gruvbox-light', name: ['Gruvbox Light', 'Gruvbox Light'], dark: false },
  { id: 'rose-pine-dawn', name: ['Rosé Pine Dawn', 'Rosé Pine Dawn'], dark: false },
  { id: 'tokyo-night', name: ['Tokyo Night', 'Tokyo Night'], dark: true },
  { id: 'catppuccin-mocha', name: ['Catppuccin Mocha', 'Catppuccin Mocha'], dark: true },
  { id: 'one-dark', name: ['One Dark', 'One Dark'], dark: true },
  { id: 'github-dark', name: ['GitHub Dark', 'GitHub Dark'], dark: true },
  { id: 'dracula', name: ['Dracula', 'Dracula'], dark: true },
  { id: 'nord', name: ['Nord', 'Nord'], dark: true },
  { id: 'gruvbox-dark', name: ['Gruvbox Dark', 'Gruvbox Dark'], dark: true },
  { id: 'solarized-dark', name: ['Solarized Dark', 'Solarized Dark'], dark: true },
  { id: 'rose-pine', name: ['Rosé Pine', 'Rosé Pine'], dark: true },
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
