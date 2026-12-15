<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import type { PluginPanel } from '@/protocol/types'
import { Icon, IconButton, Modal } from '@/ui'
import { listStep } from '@/ui/keys'
import PluginPanelBlocks from './PluginPanelBlocks.vue'

const props = defineProps<{ panel: PluginPanel }>()
const emit = defineEmits<{ close: [] }>()
const selected = ref(0)
const tab = computed(() => props.panel.tabs[selected.value])
const allItems = computed(() => tab.value.items ?? [])
const search = ref<HTMLInputElement | null>(null)
const query = ref('')
const composing = ref(false)
const items = computed(() => {
  const needle = query.value.trim().toLowerCase()
  if (!needle) return allItems.value
  const matches = (text?: string) => text?.toLowerCase().includes(needle)
  return allItems.value.filter(item => matches(item.title) || matches(item.value) ||
    item.detail.some(block => matches(block.text) || block.rows?.some(row => row.some(matches))))
})
const cursor = ref(0)
// A wide preview exists even while the keyboard is still in the list.
const inDetail = ref(false)
const split = computed(() => !narrow.value && items.value.length > 0)
const drilled = computed(() => narrow.value && inDetail.value)
const detail = computed(() => split.value || drilled.value ? items.value[cursor.value] : undefined)
const tabs = ref<HTMLElement | null>(null)
const list = ref<HTMLElement | null>(null)
const article = ref<HTMLElement | null>(null)
let scrollTop = 0

watch([selected, query], () => {
  cursor.value = 0
  if (list.value) list.value.scrollTop = 0
})

function clearSearch() {
  query.value = ''
  search.value?.focus()
}

function select(index: number) {
  if (index !== selected.value) {
    selected.value = index
    query.value = ''
  }
  const button = tabs.value?.querySelectorAll('button')[index]
  button?.focus({ preventScroll: true })
  button?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
}

function focusItem(index: number) {
  cursor.value = index
  const button = list.value?.querySelectorAll<HTMLButtonElement>('li > button')[index]
  button?.focus({ preventScroll: true })
  button?.scrollIntoView?.({ block: 'nearest' })
}

function open(index: number) {
  cursor.value = index
  inDetail.value = true
  void nextTick(() => article.value?.focus({ preventScroll: true }))
}

function back() {
  inDetail.value = false
  void nextTick(() => focusItem(cursor.value))
}

// Modal handles Escape in window capture, before the input's keydown.
function onEscape() {
  if (composing.value) return
  if (inDetail.value) back()
  else clearSearch()
}

watch(detail, () => {
  if (article.value) article.value.scrollTop = 0
})

// Preserve the list across drill-down, including a resize while reading.
watch(drilled, async hidden => {
  const focused = document.activeElement
  if (hidden) scrollTop = list.value?.scrollTop ?? 0
  await nextTick()
  if (!hidden && list.value) list.value.scrollTop = scrollTop
  // The back button moves between the mobile toolbar and the wide preview.
  if (inDetail.value && !focused?.isConnected) article.value?.focus({ preventScroll: true })
})

function onFocus(e: FocusEvent) {
  if (!narrow.value) inDetail.value = !!article.value?.contains(e.target as Node)
}

// Keep Tab inside the document. Tabs and items each have one keyboard stop.
function cycleFocus(e: KeyboardEvent) {
  const first = (e.currentTarget as HTMLElement).querySelector<HTMLElement>('[data-close]')
  const end = article.value ?? list.value
  const last = end?.querySelector<HTMLButtonElement>('button[tabindex="0"]') ?? end?.querySelector('button') ?? end
  if (!first || !last || !(e.target instanceof Element)) return
  // A horizontally overflowing table can also receive browser focus.
  const atEnd = e.target === last || !!(last.compareDocumentPosition(e.target) & Node.DOCUMENT_POSITION_FOLLOWING)
  if (e.shiftKey ? e.target !== first : !atEnd) return
  e.preventDefault()
  if (e.shiftKey) last.focus()
  else first.focus()
}

function onKey(e: KeyboardEvent) {
  if (composing.value || e.isComposing || e.keyCode === 229 || e.altKey || e.ctrlKey || e.metaKey) return
  if (e.key === 'Tab') return cycleFocus(e)
  if (!(e.target instanceof Element)) return
  const onSearch = e.target === search.value
  if (e.key === '/' && !e.shiftKey && !onSearch && !drilled.value && search.value) {
    e.preventDefault()
    search.value.focus()
    return
  }
  if (article.value?.contains(e.target)) {
    if (e.target === article.value && e.key === 'ArrowLeft') {
      e.preventDefault()
      back()
    }
    return
  }
  const onRow = e.target.matches('li > button')
  if (drilled.value || !(onSearch || onRow || tabs.value?.contains(e.target))) return
  const count = items.value.length
  const step = listStep(e)
  if (onSearch && (e.shiftKey || !count || (!step && e.key !== 'Enter'))) return
  if ((onSearch && e.key === 'Enter') || (onRow && (e.key === 'Enter' || e.key === 'ArrowRight'))) {
    open(cursor.value)
  } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    const n = props.panel.tabs.length
    select((selected.value + (e.key === 'ArrowRight' ? 1 : -1) + n) % n)
  } else if (step && count) {
    if (onRow) focusItem((cursor.value + step + count) % count)
    else focusItem(step < 0 ? count - 1 : cursor.value)
  } else if (e.key === 'Home' || e.key === 'End') {
    if (onRow) focusItem(e.key === 'Home' ? 0 : count - 1)
    else select(e.key === 'Home' ? 0 : props.panel.tabs.length - 1)
  } else return
  e.preventDefault()
}
</script>

<template>
  <Modal
    :title="panel.title" width="60rem" data-testid="plugin-panel" class="pointer-coarse:[&_[data-close]]:-m-2.5 pointer-coarse:[&_[data-close]]:p-3.5"
    :back-on-escape="inDetail || !!query || composing" @close="emit('close')" @back="onEscape" @keydown="onKey" @focusin="onFocus"
  >
    <div class="-mx-1 flex max-h-[min(38rem,calc(88dvh-6rem))] min-w-0 flex-col sm:mx-0" :class="{ 'h-[38rem]': allItems.length }">
      <nav v-show="!drilled" ref="tabs" role="tablist" :aria-label="panel.title" class="-mt-1 flex shrink-0 gap-1 overflow-x-auto border-b border-line pb-2">
        <button
          v-for="(entry, i) in panel.tabs" :key="i" type="button" role="tab" data-testid="plugin-panel-tab"
          :id="'plugin-panel-tab-' + i" :aria-selected="i === selected" :tabindex="i === selected ? 0 : -1"
          aria-controls="plugin-panel-list" :title="entry.title"
          class="max-w-[85%] shrink-0 truncate rounded-lg px-3 py-2 text-ui font-medium focus-visible:-outline-offset-2 pointer-coarse:min-h-11"
          :class="i === selected ? 'bg-selected text-selected-fg' : 'text-muted hover:bg-hover hover:text-fg'"
          @click="select(i)"
        ><bdi>{{ entry.title }}</bdi></button>
      </nav>
      <div v-if="drilled" class="-mt-1 flex shrink-0 items-center gap-3 border-b border-line pb-2 text-ui">
        <button
          type="button" data-testid="plugin-panel-back" class="inline-flex min-h-11 items-center gap-1.5 rounded-lg px-2 font-medium hover:bg-hover"
          @click="back"
        ><Icon name="back" :size="16" />{{ t('Back', '返回') }}</button>
        <bdi class="min-w-0 flex-1 truncate font-medium">{{ tab.title }}</bdi>
        <span class="shrink-0 text-muted tabular-nums">{{ cursor + 1 }} / {{ items.length }}</span>
      </div>
      <div class="flex min-h-0 flex-1 gap-5 pt-4">
        <section
          v-show="!drilled" id="plugin-panel-list" ref="list" role="tabpanel" :aria-labelledby="'plugin-panel-tab-' + selected"
          class="min-w-0 overflow-y-auto overscroll-contain focus-visible:-outline-offset-2"
          :class="[split ? 'w-[34%] shrink-0' : 'flex-1', { 'scroll-pt-14': allItems.length }]"
          :tabindex="allItems.length ? -1 : 0"
        >
          <div v-if="allItems.length" class="sticky top-0 z-10 bg-elevated pb-2">
            <div class="flex items-center gap-2 rounded-lg border border-line bg-surface pl-3 text-muted focus-within:border-accent">
              <Icon name="search" :size="16" class="shrink-0" />
              <input
                ref="search" v-model="query" type="search" autocomplete="off" autocapitalize="off" :spellcheck="false"
                :aria-label="t('Search items', '搜索条目')" :placeholder="t('Search items', '搜索条目')" aria-keyshortcuts="/"
                class="min-h-9 min-w-0 flex-1 bg-transparent text-control text-fg placeholder:text-muted focus-visible:-outline-offset-2 pointer-coarse:min-h-11 pointer-coarse:text-base [&::-webkit-search-cancel-button]:hidden"
                @compositionstart="composing = true" @compositionend="composing = false" @blur="composing = false"
              />
              <span role="status" class="shrink-0 text-meta tabular-nums" :class="{ 'pr-3': !query }">{{ items.length }} / {{ allItems.length }}</span>
              <IconButton
                v-if="query" type="button" icon="x" :label="t('Clear search', '清除搜索')"
                class="inline-flex size-9 shrink-0 items-center justify-center rounded-lg hover:bg-hover hover:text-fg focus-visible:-outline-offset-2 pointer-coarse:size-11"
                @click="clearSearch"
              />
            </div>
          </div>
          <PluginPanelBlocks :blocks="tab.blocks" />
          <p v-if="allItems.length && !items.length" class="py-6 text-center text-control text-muted">{{ t('No matches', '没有匹配项') }}</p>
          <ul v-if="items.length" class="divide-y divide-line overflow-hidden rounded-xl border border-line" :class="{ 'mt-4': tab.blocks?.length }">
            <li v-for="(item, i) in items" :key="i">
              <button
                type="button" data-testid="plugin-panel-item" :tabindex="i === cursor ? 0 : -1"
                :aria-current="i === cursor ? 'true' : undefined" :aria-controls="split ? 'plugin-panel-detail' : undefined"
                class="flex min-h-12 w-full items-center gap-2 border-l-3 px-3 py-2.5 text-left text-control [overflow-wrap:anywhere] focus-visible:-outline-offset-2"
                :class="i === cursor ? 'border-accent bg-selected text-selected-fg' : 'border-transparent hover:bg-hover'"
                @focus="cursor = i" @click="split ? focusItem(i) : open(i)"
              >
                <bdi class="min-w-0 flex-1 font-medium">{{ item.title }}</bdi>
                <bdi v-if="item.value" class="max-w-[42%] text-right text-ui text-muted tabular-nums">{{ item.value }}</bdi>
                <Icon name="chevron-right" :size="15" class="shrink-0" :class="i === cursor ? 'text-accent' : 'text-dim'" />
              </button>
            </li>
          </ul>
        </section>
        <article
          v-if="detail" id="plugin-panel-detail" ref="article" data-testid="plugin-panel-detail" tabindex="0" aria-labelledby="plugin-panel-title"
          class="min-w-0 flex-1 overflow-y-auto overscroll-contain focus-visible:-outline-offset-2" :class="{ 'border-l border-line pr-2 pl-5': split }"
        >
          <div class="mb-4 flex items-center gap-3 border-b border-line pb-3 [overflow-wrap:anywhere]">
            <h2 id="plugin-panel-title" dir="auto" class="min-w-0 flex-1 text-base font-semibold">{{ detail.title }}</h2>
            <bdi v-if="detail.value" class="max-w-[42%] rounded-md bg-surface px-2 py-1 text-ui text-muted tabular-nums">{{ detail.value }}</bdi>
            <IconButton
              v-if="split" data-testid="plugin-panel-back" icon="back" :label="t('Back', '返回')"
              class="shrink-0 rounded-lg p-2 text-muted hover:bg-hover hover:text-fg pointer-coarse:p-3" @click="back"
            />
          </div>
          <PluginPanelBlocks :key="`${selected}:${cursor}`" :blocks="detail.detail" />
        </article>
      </div>
    </div>
  </Modal>
</template>
