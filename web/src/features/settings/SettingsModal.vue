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

function select(id: string) {
  const proceed = () => {
    picked.value = id
    void nextTick(focusCurrent)
  }
  if (id === current.value?.id) proceed()
  else leave(proceed)
}

function onKey(e: KeyboardEvent) {
  const list = sections.value
  const i = list.findIndex((s) => s.id === current.value?.id)
  let next = -1
  if (e.key === 'ArrowDown' || e.key === 'ArrowRight') next = (i + 1) % list.length
  else if (e.key === 'ArrowUp' || e.key === 'ArrowLeft') next = (i - 1 + list.length) % list.length
  else if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = list.length - 1
  if (next < 0 || !list.length) return
  e.preventDefault()
  select(list[next].id)
}
</script>

<template>
  <Modal :title="t('Settings', '设置')" :width="delegates ? '56.5rem' : '50rem'" back-on-escape @back="onEscape" @close="close">
    <div class="flex flex-col gap-3 md:flex-row" data-testid="settings"
      :class="delegates ? 'h-[min(44rem,calc(90dvh-5.5rem))] md:h-[min(38.5rem,calc(90dvh-5.5rem))] md:gap-6 md:pr-1'
        : 'h-[min(40rem,calc(90dvh-6rem))] md:gap-5'">
      <nav
        ref="tabs" role="tablist" :aria-label="t('Settings groups', '设置分组')"
        class="-mt-2 flex shrink-0 gap-1 overflow-x-auto border-b border-line pb-2
          md:mt-0 md:flex-col md:overflow-x-hidden md:overflow-y-auto md:border-r md:border-b-0 md:pr-4"
        :class="delegates ? 'md:w-36 md:gap-1.5' : 'md:w-40'"
        @keydown="onKey"
      >
        <button
          v-for="s in sections" :key="s.id" type="button" role="tab"
          :id="'settings-tab-' + s.id" :data-testid="'settings-tab-' + s.id"
          :aria-selected="s.id === current?.id" :aria-controls="'settings-panel-' + s.id"
          :tabindex="s.id === current?.id ? 0 : -1"
          class="min-h-9 shrink-0 rounded-lg px-2 py-2 text-left text-[13px] whitespace-nowrap transition-colors
            focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-inset focus-visible:outline-none md:w-full md:truncate md:px-3"
          :class="s.id === current?.id ? 'bg-selected font-medium text-accent' : 'text-muted hover:bg-hover hover:text-fg'"
          @click="select(s.id)"
        >{{ s.title() }}</button>
      </nav>
      <section
        v-if="current" :key="current.id" role="tabpanel" :id="'settings-panel-' + current.id"
        :aria-labelledby="'settings-tab-' + current.id" :data-section="current.id" class="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-0.5"
      >
        <h3 v-if="!delegates" class="mb-3 text-[15px] font-semibold">{{ current.title() }}</h3>
        <component :is="current.component" ref="panel" />
      </section>
    </div>
  </Modal>
</template>
