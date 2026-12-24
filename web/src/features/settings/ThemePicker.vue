<script setup lang="ts">
import { nextTick, ref } from 'vue'
import { t } from '@/lib/i18n'
import { setSystemThemes, setTheme, ui, type ThemeName } from '@/stores/ui'
import { THEMES, type ThemeInfo } from '@/styles/themes'
import ThemeSwatch from './ThemeSwatch.vue'

/**
 * A compact theme chooser: "System" on one row (with its light and dark
 * themes beside it while chosen), then every theme as a one-line chip in
 * one grid, four to a row (two on phones), all laid out: no groups and no
 * scrolling. A click or the arrow keys apply and save a theme at once.
 * Pointing at a theme never changes the colours.
 */
const name = (th: ThemeInfo) => t(...th.name)
const lights = THEMES.filter(th => !th.dark)
const darks = THEMES.filter(th => th.dark)
/** Every theme in one grid, light ones first; no group headings. */
const all = [...lights, ...darks]
/** Keyboard order of the options. */
const order = ['system', ...all.map(th => th.id)]

const root = ref<HTMLElement | null>(null)

function pick(theme: ThemeName) {
  if (ui.theme !== theme) setTheme(theme)
}

function changeSystem(dark: boolean, value: string) {
  setSystemThemes(dark ? ui.systemLight : value, dark ? value : ui.systemDark)
}

// ---- keyboard: one tab stop, arrows move and apply ----
async function onKey(e: KeyboardEvent) {
  if (e.target instanceof Element && e.target.closest('select')) return
  const keys: Record<string, number> = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }
  let i = order.indexOf(ui.theme)
  if (e.key in keys) i = (i + keys[e.key] + order.length) % order.length
  else if (e.key === 'Home') i = 0
  else if (e.key === 'End') i = order.length - 1
  else return
  e.preventDefault()
  pick(order[i])
  await nextTick()
  const el = root.value?.querySelector<HTMLElement>(`[data-theme-option="${CSS.escape(order[i])}"]`)
  el?.focus()
  el?.scrollIntoView({ block: 'nearest' })
}

const chip = (on: boolean) =>
  on ? 'bg-selected font-medium text-fg ring-1 ring-accent' : 'text-muted hover:bg-hover hover:text-fg'
</script>

<template>
  <div class="space-y-1.5">
    <div
      ref="root"
      role="radiogroup"
      :aria-label="t('Theme', '主题')"
      class="overflow-hidden rounded-lg border border-line bg-surface"
      data-testid="theme-grid"
      @keydown="onKey"
    >
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line p-1">
        <button
          type="button"
          role="radio"
          :aria-checked="ui.theme === 'system'"
          :aria-label="t('System', '跟随系统')"
          :tabindex="ui.theme === 'system' ? 0 : -1"
          data-theme-option="system"
          class="flex h-9 min-w-0 items-center gap-2 rounded-md px-2 text-left text-[13px] transition-colors"
          :class="chip(ui.theme === 'system')"
          @click="pick('system')"
        >
          <span class="flex shrink-0">
            <ThemeSwatch :palette="ui.systemLight" class="rounded-r-none border-r-0" />
            <ThemeSwatch :palette="ui.systemDark" class="rounded-l-none" />
          </span>
          <span class="truncate">{{ t('System', '跟随系统') }}</span>
        </button>
        <div v-if="ui.theme === 'system'" class="flex w-full min-w-0 items-center gap-2 px-1 pb-1 text-xs text-muted sm:w-auto sm:flex-1 sm:px-0 sm:pb-0" data-testid="system-themes">
          <label v-for="dark in [false, true]" :key="String(dark)" class="flex min-w-0 flex-1 items-center gap-1.5">
            <span class="shrink-0">{{ dark ? t('Dark OS', '深色时') : t('Light OS', '浅色时') }}</span>
            <select
              class="h-8 min-w-0 flex-1 rounded-md border border-line bg-bg px-1.5 text-[13px] text-fg"
              :data-testid="dark ? 'system-dark' : 'system-light'"
              :aria-label="dark ? t('When the system is dark', '系统为深色时') : t('When the system is light', '系统为浅色时')"
              :value="dark ? ui.systemDark : ui.systemLight"
              @change="changeSystem(dark, ($event.target as HTMLSelectElement).value)"
            >
              <option v-for="th in dark ? darks : lights" :key="th.id" :value="th.id">{{ name(th) }}</option>
            </select>
          </label>
        </div>
      </div>
      <div class="grid grid-cols-2 gap-0.5 p-1 sm:grid-cols-4" data-testid="theme-list">
        <button
          v-for="th in all"
          :key="th.id"
          type="button"
          role="radio"
          :aria-checked="ui.theme === th.id"
          :aria-label="name(th)"
          :tabindex="ui.theme === th.id ? 0 : -1"
          :data-theme-option="th.id"
          class="flex h-9 min-w-0 items-center gap-1 rounded-md px-1 text-left text-[13px] transition-colors sm:text-xs"
          :class="chip(ui.theme === th.id)"
          :title="name(th)"
          @click="pick(th.id)"
        >
          <ThemeSwatch :palette="th.id" small />
          <span class="truncate" data-testid="theme-name">{{ name(th) }}</span>
        </button>
      </div>
    </div>
  </div>
</template>
