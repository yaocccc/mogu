<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { t } from '@/lib/i18n'
import type { PluginPanel } from '@/protocol/types'
import { Icon, Modal } from '@/ui'
import { listStep } from '@/ui/keys'
import PluginPanelBlocks from './PluginPanelBlocks.vue'

const props = defineProps<{ panel: PluginPanel }>()
const emit = defineEmits<{ close: [] }>()
const selected = ref(0)
const tab = computed(() => props.panel.tabs[selected.value])
const items = computed(() => tab.value.items ?? [])
const cursor = ref(-1)
const inDetail = ref(false)
const detail = computed(() => inDetail.value ? items.value[cursor.value] : undefined)
const tabs = ref<HTMLElement | null>(null)
const list = ref<HTMLElement | null>(null)
const article = ref<HTMLElement | null>(null)
let scrollTop = 0

function select(index: number) {
  selected.value = index
  cursor.value = -1
  if (list.value) list.value.scrollTop = 0
  const button = tabs.value?.querySelectorAll('button')[index]
  button?.focus({ preventScroll: true })
  button?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
}

function focusItem(index: number, restore = false) {
  cursor.value = index
  const button = list.value?.querySelectorAll('button')[index]
  button?.focus({ preventScroll: true })
  if (!restore) button?.scrollIntoView?.({ block: 'nearest' })
}

function open(index: number) {
  scrollTop = list.value?.scrollTop ?? 0
  cursor.value = index
  inDetail.value = true
  void nextTick(() => article.value?.focus({ preventScroll: true }))
}

function back() {
  inDetail.value = false
  void nextTick(() => {
    if (list.value) list.value.scrollTop = scrollTop
    focusItem(cursor.value, true)
  })
}

// Keep Tab inside the document. Tabs and items each have one keyboard stop.
function cycleFocus(e: KeyboardEvent) {
  const first = (e.currentTarget as HTMLElement).querySelector<HTMLElement>('[data-close]')
  const last = article.value ?? list.value?.querySelector<HTMLElement>('button[tabindex="0"]') ?? list.value
  if (!first || !last || e.target !== (e.shiftKey ? first : last)) return
  e.preventDefault()
  if (e.shiftKey) last.focus()
  else first.focus()
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing || e.altKey || e.ctrlKey || e.metaKey) return
  if (e.key === 'Tab') return cycleFocus(e)
  if (inDetail.value) return
  if (e.target instanceof Element && e.target.closest('[data-close]')) return
  const count = items.value.length
  const step = listStep(e)
  if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    const n = props.panel.tabs.length
    select((selected.value + (e.key === 'ArrowRight' ? 1 : -1) + n) % n)
  } else if (step && count) {
    const start = cursor.value < 0 && step < 0 ? 0 : cursor.value
    focusItem((start + step + count) % count)
  } else if (e.key === 'Home' || e.key === 'End') {
    if (cursor.value < 0) select(e.key === 'Home' ? 0 : props.panel.tabs.length - 1)
    else focusItem(e.key === 'Home' ? 0 : count - 1)
  } else if (e.key === 'Enter' && cursor.value >= 0) open(cursor.value)
  else return
  e.preventDefault()
}
</script>

<template>
  <Modal
    :title="panel.title" width="42rem" data-testid="plugin-panel"
    :back-on-escape="inDetail" @close="emit('close')" @back="back" @keydown="onKey"
  >
    <div class="-mx-1 flex max-h-[min(36rem,calc(88dvh-6rem))] min-w-0 flex-col sm:mx-0">
      <nav v-show="!detail" ref="tabs" role="tablist" :aria-label="panel.title" class="-mt-1 flex shrink-0 gap-1 overflow-x-auto border-b border-line pb-2">
        <button
          v-for="(entry, i) in panel.tabs" :key="i" type="button" role="tab" data-testid="plugin-panel-tab"
          :id="'plugin-panel-tab-' + i" :aria-selected="i === selected" :tabindex="i === selected ? 0 : -1"
          aria-controls="plugin-panel-list" :title="entry.title"
          class="max-w-[85%] shrink-0 truncate rounded-lg px-3 py-1.5 text-ui font-medium focus-visible:-outline-offset-2 pointer-coarse:min-h-10"
          :class="i === selected ? 'bg-selected text-selected-fg' : 'text-muted hover:bg-hover hover:text-fg'"
          @click="select(i)" @focus="cursor = -1"
        ><bdi>{{ entry.title }}</bdi></button>
      </nav>
      <section
        v-show="!detail" id="plugin-panel-list" ref="list" role="tabpanel" :aria-labelledby="'plugin-panel-tab-' + selected"
        class="min-h-0 overflow-y-auto overscroll-contain pt-4" :tabindex="items.length ? -1 : 0"
      >
        <PluginPanelBlocks :blocks="tab.blocks" />
        <ul v-if="items.length" class="divide-y divide-line overflow-hidden rounded-xl border border-line" :class="{ 'mt-4': tab.blocks?.length }">
          <li v-for="(item, i) in items" :key="i">
            <button
              type="button" data-testid="plugin-panel-item" :tabindex="i === Math.max(0, cursor) ? 0 : -1"
              class="flex min-h-11 w-full items-center gap-2 px-3 py-2 text-left text-ui [overflow-wrap:anywhere] focus-visible:-outline-offset-2 sm:gap-3 sm:px-4 sm:py-2.5 sm:text-control"
              :class="i === cursor ? 'bg-selected text-selected-fg' : 'hover:bg-hover'"
              @focus="cursor = i" @click="open(i)"
            >
              <bdi class="min-w-0 flex-1 font-medium">{{ item.title }}</bdi>
              <bdi v-if="item.value" class="max-w-[42%] text-right text-meta text-muted tabular-nums sm:text-ui">{{ item.value }}</bdi>
              <Icon name="chevron-right" :size="15" class="shrink-0 text-dim" />
            </button>
          </li>
        </ul>
      </section>
      <template v-if="detail">
        <button
          type="button" data-testid="plugin-panel-back" class="-mt-1 mb-2 inline-flex min-h-8 shrink-0 items-center gap-1.5 self-start rounded-md pr-2 text-ui font-medium text-muted hover:text-fg pointer-coarse:min-h-10"
          @click="back"
        ><Icon name="back" :size="15" />{{ t('Back', '返回') }}</button>
        <article ref="article" data-testid="plugin-panel-detail" tabindex="0" class="min-h-0 overflow-y-auto overscroll-contain outline-none">
          <div class="mb-4 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 border-b border-line pb-3 [overflow-wrap:anywhere]">
            <h2 dir="auto" class="text-base font-semibold">{{ detail.title }}</h2>
            <bdi v-if="detail.value" class="text-ui text-muted tabular-nums">{{ detail.value }}</bdi>
          </div>
          <PluginPanelBlocks :blocks="detail.detail" />
        </article>
      </template>
    </div>
  </Modal>
</template>
