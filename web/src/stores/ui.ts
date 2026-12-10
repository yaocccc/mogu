import { markRaw, reactive, watch, type Component } from 'vue'
import { language, isLanguage, type Language } from '@/lib/i18n'
import { localId } from '@/lib/id'
import { isThemeId, themeInfo, type ThemeId } from '@/styles/themes'
import { loadPref, savePref } from './prefs'

/**
 * Presentation state: language, theme, toasts, the modal layer stack and the
 * details (inspector) pane. Nothing here is sent to the daemon.
 */

/** The theme preference: "system" or a concrete theme (src/styles/themes.ts). */
export type ThemeName = 'system' | ThemeId
export type ToastLevel = 'info' | 'success' | 'warning' | 'error'

export interface Toast {
  id: string
  level: ToastLevel
  text: string
  /** Optional title in front of the text (e.g. the session of a notice). */
  title?: string
  until: number
}

export interface Layer {
  id: string
  component: Component
  props: Record<string, unknown>
}

export interface InspectorSpec {
  /** Stable key: opening the same key again replaces the content. */
  key: string
  title: string
  component: Component
  props?: Record<string, unknown>
}

export const ui = reactive({
  theme: 'system' as ThemeName,
  /** Themes used by "system" while the OS is light or dark (saved). */
  systemLight: 'light' as ThemeId,
  systemDark: 'dark' as ThemeId,
  /** The concrete palette in use (theme resolved against the OS). */
  palette: 'light' as ThemeId,
  sidebarSide: 'left' as 'left' | 'right',
  /** Wide screens: the sidebar column is hidden (saved). */
  sidebarHidden: false,
  sidebarWidth: 288,
  /** Show the model's thinking in transcripts (saved; /thoughts). */
  showThinking: true,
  inspectorWidth: 440,
  /** Narrow screens: the sidebar drawer is open. */
  drawerOpen: false,
  toasts: [] as Toast[],
  layers: [] as Layer[],
  /** Stack of inspector pages; the last one is shown. */
  inspector: [] as InspectorSpec[],
})

// ---- language and theme ----

export function setLanguage(l: Language): void {
  language.value = l
  savePref('language', l)
}

export function setTheme(theme: ThemeName): void {
  ui.theme = theme === 'system' || isThemeId(theme) ? theme : 'system'
  savePref('theme', ui.theme)
  applyTheme()
}

/** setSystemThemes picks the themes "system" uses for a light and a dark OS. */
export function setSystemThemes(light: ThemeId, dark: ThemeId): void {
  if (themeInfo(light)?.dark === false) ui.systemLight = light
  if (themeInfo(dark)?.dark === true) ui.systemDark = dark
  savePref('systemThemes', { light: ui.systemLight, dark: ui.systemDark })
  applyTheme()
}

function prefersDark(): boolean {
  return typeof window !== 'undefined' && !!window.matchMedia?.('(prefers-color-scheme: dark)').matches
}

/** resolveTheme is the palette the preference stands for right now. */
export function resolveTheme(theme: ThemeName = ui.theme): ThemeId {
  if (theme !== 'system') return isThemeId(theme) ? theme : 'light'
  return prefersDark() ? ui.systemDark : ui.systemLight
}

let followingOS = false

/**
 * applyTheme writes <html data-theme> (the preference) and data-palette (the
 * palette in use), and follows OS light/dark changes while "system" is set.
 */
export function applyTheme(): void {
  ui.palette = resolveTheme()
  if (typeof document === 'undefined') return
  document.documentElement.dataset.theme = ui.theme
  document.documentElement.dataset.palette = ui.palette
  if (!followingOS && typeof window !== 'undefined' && window.matchMedia) {
    followingOS = true
    window.matchMedia('(prefers-color-scheme: dark)').addEventListener?.('change', () => applyTheme())
  }
}

export function setSidebarSide(side: 'left' | 'right'): void {
  ui.sidebarSide = side
  savePref('sidebarSide', side)
}

/** setSidebarHidden hides or shows the sidebar column on wide screens. */
export function setSidebarHidden(hidden: boolean): void {
  ui.sidebarHidden = hidden
  savePref('sidebarHidden', hidden)
}

/** setShowThinking shows or hides thinking in every transcript (saved). */
export function setShowThinking(show: boolean): void {
  ui.showThinking = show
  savePref('showThinking', show)
}

/** loadUIPrefs reads saved presentation preferences (call once at start). */
export function loadUIPrefs(): void {
  const l = loadPref<unknown>('language', null)
  if (isLanguage(l)) language.value = l
  const th = loadPref<unknown>('theme', 'system')
  ui.theme = isThemeId(th) ? th : 'system'
  const sys = loadPref<{ light?: unknown; dark?: unknown } | null>('systemThemes', null)
  ui.systemLight = isThemeId(sys?.light) && themeInfo(sys.light)?.dark === false ? sys.light : 'light'
  ui.systemDark = isThemeId(sys?.dark) && themeInfo(sys.dark)?.dark === true ? sys.dark : 'dark'
  ui.sidebarSide = loadPref<unknown>('sidebarSide', 'left') === 'right' ? 'right' : 'left'
  ui.sidebarHidden = loadPref<unknown>('sidebarHidden', false) === true
  ui.showThinking = loadPref<unknown>('showThinking', true) !== false
  const sw = Number(loadPref('sidebarWidth', 288))
  ui.sidebarWidth = Number.isFinite(sw) ? Math.min(520, Math.max(220, sw)) : 288
  const iw = Number(loadPref('inspectorWidth', 440))
  ui.inspectorWidth = Number.isFinite(iw) ? Math.min(900, Math.max(320, iw)) : 440
  applyTheme()
  if (typeof document !== 'undefined') document.documentElement.lang = language.value === 'zh' ? 'zh-CN' : 'en'
}

watch(language, (l) => {
  if (typeof document !== 'undefined') document.documentElement.lang = l === 'zh' ? 'zh-CN' : 'en'
})

// ---- toasts ----

const toastTimers = new Map<string, ReturnType<typeof setTimeout>>()

export function toast(level: ToastLevel, text: string, opts: { title?: string; ms?: number } = {}): string {
  const ms = opts.ms ?? (level === 'error' ? 8000 : level === 'warning' ? 6000 : 3500)
  const id = localId('toast')
  ui.toasts.push({ id, level, text, title: opts.title, until: Date.now() + ms })
  if (ui.toasts.length > 5) dismissToast(ui.toasts[0].id)
  toastTimers.set(id, setTimeout(() => dismissToast(id), ms))
  return id
}

export function dismissToast(id: string): void {
  clearTimeout(toastTimers.get(id))
  toastTimers.delete(id)
  const i = ui.toasts.findIndex((t) => t.id === id)
  if (i >= 0) ui.toasts.splice(i, 1)
}

// ---- layers (modals, sheets) ----

/** openLayer shows a component above everything (closed by closeLayer or Esc). */
export function openLayer(component: Component, props: Record<string, unknown> = {}): string {
  const id = localId('layer')
  ui.layers.push({ id, component: markRaw(component), props })
  return id
}

export function closeLayer(id?: string): void {
  if (id === undefined) {
    ui.layers.pop()
    return
  }
  const i = ui.layers.findIndex((l) => l.id === id)
  if (i >= 0) ui.layers.splice(i, 1)
}

export function closeAllLayers(): void {
  ui.layers.splice(0)
}

// ---- inspector (details pane) ----

/** openInspector replaces the pane's pages with one page. */
export function openInspector(spec: InspectorSpec): void {
  ui.inspector.splice(0, ui.inspector.length, { ...spec, component: markRaw(spec.component) })
}

/** pushInspector opens a nested page (Back returns to the previous one). */
export function pushInspector(spec: InspectorSpec): void {
  ui.inspector.push({ ...spec, component: markRaw(spec.component) })
}

/** backInspector closes the top page; the pane closes with its last page. */
export function backInspector(): void {
  ui.inspector.pop()
}

export function closeInspector(): void {
  ui.inspector.splice(0)
}

export function setPaneWidth(which: 'sidebar' | 'inspector', px: number): void {
  if (which === 'sidebar') {
    ui.sidebarWidth = Math.round(Math.min(520, Math.max(220, px)))
    savePref('sidebarWidth', ui.sidebarWidth)
  } else {
    ui.inspectorWidth = Math.round(Math.min(900, Math.max(320, px)))
    savePref('inspectorWidth', ui.inspectorWidth)
  }
}
