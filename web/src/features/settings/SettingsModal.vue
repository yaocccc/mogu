<script setup lang="ts">
import { computed, nextTick, onMounted, ref, type Component } from 'vue'
import { t } from '@/lib/i18n'
import { Modal } from '@/ui'
import AppearanceSection from './AppearanceSection.vue'
import BackendToolsSection from './BackendToolsSection.vue'
import ConnectionSection from './ConnectionSection.vue'
import DelegatesSection from './DelegatesSection.vue'
import PluginsSection from './PluginsSection.vue'
import SidebarSection from './SidebarSection.vue'
import UsageSection from './UsageSection.vue'

interface SettingsSection {
  id: string
  title: () => string
  component: Component
}

const SETTINGS_SECTIONS: readonly SettingsSection[] = [
  { id: 'appearance', title: () => t('Appearance', '外观'), component: AppearanceSection },
  { id: 'sidebar', title: () => t('Sidebar', '侧栏'), component: SidebarSection },
  { id: 'usage', title: () => t('Plan quota', '套餐额度'), component: UsageSection },
  { id: 'backend-tools', title: () => t('Backend tools', '后端工具'), component: BackendToolsSection },
  { id: 'delegates', title: () => t('Subagents', '子会话'), component: DelegatesSection },
  { id: 'plugins', title: () => t('Plugins', '插件'), component: PluginsSection },
  { id: 'connection', title: () => t('Connection', '连接'), component: ConnectionSection },
]

/**
 * /setting: settings sections as groups, one shown at a time
 * (a side list on wide screens, a scrolling tab row on phones).
 * Each section owns its changes; closing never submits a draft.
 */
const props = defineProps<{ initialSection?: string }>()
const emit = defineEmits<{ close: [] }>()
const sections = computed(() => SETTINGS_SECTIONS)
const picked = ref(props.initialSection ?? '')
const current = computed(() => sections.value.find((s) => s.id === picked.value) ?? sections.value[0])
const delegates = computed(() => current.value?.id === 'delegates')
const tabs = ref<HTMLElement | null>(null)
const panelEl = ref<HTMLElement | null>(null)
const panel = ref<{
  cancelMove?: () => boolean
  cancelEdit?: () => boolean
  confirmSwitch?: (proceed: () => void) => void
}>()

function leave(proceed: () => void) {
  if (panel.value?.confirmSwitch) panel.value.confirmSwitch(proceed)
  else proceed()
}

function close() {
  leave(() => emit('close'))
}

function onEscape() {
  if (!panel.value?.cancelMove?.() && !panel.value?.cancelEdit?.()) close()
}

function focusCurrent() {
  const tab = tabs.value?.querySelector<HTMLElement>('[aria-selected="true"]')
  tab?.focus()
  tab?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
}
onMounted(focusCurrent)

function tabStops(root: Element) {
  return Array.from(root.querySelectorAll<HTMLElement>('button, input, select, textarea, a[href], [tabindex]'))
    .filter(el => el.tabIndex >= 0 && !el.matches(':disabled') && !el.closest('[hidden], [inert]') && el.checkVisibility?.() !== false)
}

function focusPanel() {
  const root = panelEl.value
  if (!root) return
  const target = tabStops(root)[0] ?? root
  target.focus()
}

// Let controls and the tablist handle Tab first. Only wrap at the edges
// of the innermost dialog (a discard confirmation can cover the settings).
function keepFocus(e: KeyboardEvent) {
  if (e.defaultPrevented || e.isComposing || e.keyCode === 229 || e.ctrlKey || e.metaKey || e.altKey) return
  if (!(e.target instanceof HTMLElement)) return
  const dialog = e.target.closest('[role="dialog"]')
  if (!dialog) return
  const stops = tabStops(dialog)
  const first = stops[0]
  const last = stops.at(-1)
  const emptyPanel = e.target === panelEl.value && !e.target.contains(last ?? null)
  if (e.shiftKey && e.target === first) {
    e.preventDefault()
    last?.focus()
  } else if (!e.shiftKey && (e.target === last || emptyPanel)) {
    e.preventDefault()
    first?.focus()
  }
}

function select(id: string) {
  if (id === current.value?.id) {
    if (!panel.value?.cancelEdit?.()) focusCurrent()
    return
  }
  // A click has focused the proposed tab. Keep the selected tab as the
  // return point if the current panel blocks the switch or asks to discard.
  if (panel.value?.confirmSwitch) focusCurrent()
  leave(() => {
    picked.value = id
    void nextTick(focusCurrent)
  })
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229 || e.ctrlKey || e.metaKey || e.altKey) return
  const target = e.target instanceof Element ? e.target.closest('[role="tab"]') : null
  if (!target) return
  if (e.key === 'Enter') {
    e.preventDefault()
    focusPanel()
    return
  }
  if (e.key !== 'Tab') return
  const list = sections.value
  const i = list.findIndex((s) => s.id === current.value?.id)
  if (i < 0) return
  const next = e.shiftKey ? i - 1 : i + 1
  if (next < 0 || next >= list.length) return
  e.preventDefault()
  select(list[next].id)
}
</script>

<template>
  <Modal :title="t('Settings', '设置')" width="50rem" back-on-escape @back="onEscape" @close="close" @keydown.tab="keepFocus">
    <div class="flex h-[min(40rem,calc(90dvh-6rem))] flex-col gap-3 md:flex-row md:gap-4" data-testid="settings">
      <nav
        ref="tabs" role="tablist" :aria-label="t('Settings groups', '设置分组')"
        class="-mt-2 flex shrink-0 gap-1 overflow-x-auto border-b border-line pb-2
          md:mt-0 md:w-40 md:flex-col md:overflow-x-hidden md:overflow-y-auto md:border-r md:border-b-0 md:pr-4 md:pb-0"
        @keydown="onKey"
      >
        <button
          v-for="s in sections" :key="s.id" type="button" role="tab"
          :id="'settings-tab-' + s.id" :data-testid="'settings-tab-' + s.id"
          :aria-selected="s.id === current?.id" :aria-controls="'settings-panel-' + s.id"
          :tabindex="s.id === current?.id ? 0 : -1"
          class="min-h-9 shrink-0 rounded-lg px-2 py-2 text-left text-[13px] whitespace-nowrap max-md:min-h-10
            focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-inset focus-visible:outline-none md:w-full md:truncate md:px-3"
          :class="s.id === current?.id ? 'bg-selected font-medium text-accent' : 'text-muted hover:bg-hover hover:text-fg'"
          @click="select(s.id)"
        >{{ s.title() }}</button>
      </nav>
      <section
        v-if="current" :key="current.id" ref="panelEl" role="tabpanel" :id="'settings-panel-' + current.id"
        :aria-labelledby="'settings-tab-' + current.id" :data-section="current.id" tabindex="-1"
        class="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-0.5 focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-inset focus:outline-none"
      >
        <h3 v-if="!delegates" class="mb-3 flex min-h-9 items-center text-[15px] font-semibold">{{ current.title() }}</h3>
        <component :is="current.component" ref="panel" />
      </section>
    </div>
  </Modal>
</template>
