<script setup lang="ts">
import { computed, nextTick, onMounted, ref, useId, watch } from 'vue'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { oneLine } from '@/lib/format'
import type { DisplayRow, PluginView } from '@/protocol/types'
import { Icon, IconButton, Modal } from '@/ui'
import { listStep } from '@/ui/keys'
import { browsePage } from './browse'
import { displayText } from './display'
import DisplayBlocks from './DisplayBlocks.vue'
import DisplayTabBar from './DisplayTabBar.vue'
import PluginSpans from './PluginSpans.vue'

const props = defineProps<{ view: PluginView }>()
const emit = defineEmits<{ close: [] }>()
const id = useId()
const inspector = props.view.container === 'inspector'
const compact = computed(() => inspector || narrow.value)
const title = oneLine(props.view.title)
const selected = ref(0)
// A single top-level tab group gets the shell's navigation and scrolling.
// Arbitrary nested groups remain ordinary DisplayBlocks.
const pages = props.view.blocks.length === 1 && props.view.blocks[0].kind === 'tabs' ? props.view.blocks[0].tabs : undefined
const tab = computed(() => pages?.[selected.value])
const page = computed(() => browsePage(tab.value?.blocks ?? props.view.blocks))
const search = ref<HTMLInputElement | null>(null)
const query = ref('')
const composing = ref(false)
const results = computed(() => page.value.search(query.value))
const items = computed(() => results.value.items)
const cursor = ref(0)
// A wide preview exists even while the keyboard is still in the list.
const inDetail = ref(false)
const split = computed(() => !compact.value && !!items.value[cursor.value]?.blocks?.length)
const drilled = computed(() => compact.value && inDetail.value)
const detail = computed(() => split.value || drilled.value ? items.value[cursor.value] : undefined)
const tabs = ref<HTMLElement | null>(null)
const list = ref<HTMLElement | null>(null)
const article = ref<HTMLElement | null>(null)
let scrollTop = 0

onMounted(() => {
  if (inspector || !pages) (tabs.value?.querySelector('button') ?? search.value ?? list.value)?.focus()
})

function browse(row: DisplayRow) {
  const i = results.value.positions.get(row)!
  const current = i === cursor.value
  return {
    'data-testid': 'plugin-panel-item', 'data-result': i, tabindex: current ? 0 : -1,
    'aria-current': current ? 'true' as const : undefined, 'aria-controls': split.value && current ? id + '-detail' : undefined,
    class: ['min-h-12 border-l-3 px-3 py-2.5 text-control focus-visible:-outline-offset-2',
      current ? 'border-accent bg-selected text-selected-fg' : 'border-transparent hover:bg-hover'],
    onFocus: () => { cursor.value = i },
    onClick: () => compact.value && row.blocks?.length ? open(i) : focusItem(i),
  }
}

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
  const button = list.value?.querySelector<HTMLButtonElement>(`[data-result="${index}"]`)
  for (let parent = button?.closest('details'); parent; parent = parent.parentElement?.closest('details')) parent.open = true
  button?.focus({ preventScroll: true })
  button?.scrollIntoView?.({ block: 'nearest' })
}

function open(index: number) {
  if (!items.value[index]?.blocks?.length) return focusItem(index)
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
  if (!compact.value) inDetail.value = !!article.value?.contains(e.target as Node)
}

// Keep Tab inside the document. Tabs and items each have one keyboard stop.
function cycleFocus(e: KeyboardEvent) {
  const first = (e.currentTarget as HTMLElement).querySelector<HTMLElement>('[data-close]')
  const end = article.value ?? list.value
  const stops = end?.querySelectorAll<HTMLElement>('input, summary, button:not([disabled],[tabindex="-1"]), [tabindex="0"]')
  const last = Array.from(stops ?? []).reverse().find(el => {
    const parent = el.tagName === 'SUMMARY' ? el.parentElement?.parentElement : el.parentElement
    return !parent?.closest('details:not([open]), [hidden]')
  }) ?? end
  if (!first || !last || !(e.target instanceof Element)) return
  // A horizontally overflowing table can also receive browser focus.
  const atEnd = e.target === last || !!(last.compareDocumentPosition(e.target) & Node.DOCUMENT_POSITION_FOLLOWING)
  if (e.shiftKey ? e.target !== first : !atEnd) return
  e.preventDefault()
  if (e.shiftKey) last.focus()
  else first.focus()
}

function onKey(e: KeyboardEvent) {
  if (inspector && e.key === 'Escape' && (inDetail.value || query.value || composing.value || e.isComposing)) {
    e.preventDefault()
    if (!e.isComposing) onEscape()
    return
  }
  if (e.defaultPrevented || composing.value || e.isComposing || e.keyCode === 229 || e.altKey || e.ctrlKey || e.metaKey) return
  if (e.key === 'Tab' && !inspector) return cycleFocus(e)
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
  const onRow = e.target.matches('[data-result]')
  if (drilled.value || !(onSearch || onRow || tabs.value?.contains(e.target))) return
  const count = items.value.length
  const step = listStep(e)
  if (onSearch && (e.shiftKey || !count || (!step && e.key !== 'Enter'))) return
  if ((onSearch && e.key === 'Enter') || (onRow && (e.key === 'Enter' || e.key === 'ArrowRight'))) {
    open(cursor.value)
  } else if (pages && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
    const n = pages.length
    select((selected.value + (e.key === 'ArrowRight' ? 1 : -1) + n) % n)
  } else if (step && count) {
    if (onRow) focusItem((cursor.value + step + count) % count)
    else focusItem(step < 0 ? count - 1 : cursor.value)
  } else if (e.key === 'Home' || e.key === 'End') {
    if (onRow) focusItem(e.key === 'Home' ? 0 : count - 1)
    else if (pages) select(e.key === 'Home' ? 0 : pages.length - 1)
  } else return
  e.preventDefault()
}
</script>

<template>
  <component
    :is="inspector ? 'div' : Modal" data-testid="plugin-panel" @keydown="onKey" @focusin="onFocus"
    v-bind="inspector ? { class: 'h-full p-3' } : {
      title, width: '60rem', class: 'max-md:[&_[data-close]]:-m-2.5 max-md:[&_[data-close]]:p-3.5',
      backOnEscape: inDetail || !!query || composing, onClose: () => emit('close'), onBack: onEscape,
    }"
  >
    <div class="flex min-w-0 select-text flex-col text-ui" :class="inspector ? 'h-full' : ['-mx-1 max-h-[min(38rem,calc(88dvh-6rem))] sm:mx-0', { 'h-[38rem]': page.count }]">
      <div v-if="pages && tab" v-show="!drilled" ref="tabs" class="-mt-1 shrink-0">
        <DisplayTabBar :tabs="pages" :active="tab" :id-base="id" :label="title" :panel-id="id + '-list'" class="pb-2" @select="select" />
      </div>
      <div v-if="drilled" class="-mt-1 flex shrink-0 items-center gap-3 border-b border-line pb-2 text-ui">
        <button
          type="button" data-testid="plugin-panel-back" class="inline-flex min-h-11 items-center gap-1.5 rounded-lg px-2 font-medium hover:bg-hover"
          @click="back"
        ><Icon name="back" :size="16" />{{ t('Back', '返回') }}</button>
        <bdi class="min-w-0 flex-1 truncate font-medium">{{ oneLine(tab?.title) || title }}</bdi>
        <span class="shrink-0 text-muted tabular-nums">{{ cursor + 1 }} / {{ items.length }}</span>
      </div>
      <div class="flex min-h-0 flex-1 gap-5 pt-4">
        <section
          v-show="!drilled" :id="id + '-list'" ref="list" :role="pages ? 'tabpanel' : 'region'"
          :aria-labelledby="pages ? id + '-tab-' + selected : undefined" :aria-label="pages ? undefined : title"
          class="min-w-0 overflow-y-auto overscroll-contain focus-visible:-outline-offset-2"
          :class="[split ? 'w-[34%] shrink-0' : 'flex-1', { 'scroll-pt-14': page.count }]"
          :tabindex="page.count ? -1 : 0"
        >
          <div v-if="page.count" class="sticky top-0 z-10 bg-elevated pb-2">
            <div class="flex items-center gap-2 rounded-lg border border-line bg-surface pl-3 text-muted focus-within:border-accent">
              <Icon name="search" :size="16" class="shrink-0" />
              <input
                ref="search" v-model="query" type="search" autocomplete="off" autocapitalize="off" :spellcheck="false"
                :aria-label="t('Search items', '搜索条目')" :placeholder="t('Search items', '搜索条目')" aria-keyshortcuts="/"
                class="min-h-9 min-w-0 flex-1 bg-transparent text-control text-fg placeholder:text-muted focus-visible:-outline-offset-2 max-md:min-h-11 max-md:text-base [&::-webkit-search-cancel-button]:hidden"
                @compositionstart="composing = true" @compositionend="composing = false" @blur="composing = false"
              />
              <span role="status" class="shrink-0 text-meta tabular-nums" :class="{ 'pr-3': !query }">{{ items.length }} / {{ page.count }}</span>
              <IconButton
                v-if="query" type="button" icon="x" :label="t('Clear search', '清除搜索')"
                class="inline-flex size-9 shrink-0 items-center justify-center rounded-lg hover:bg-hover hover:text-fg focus-visible:-outline-offset-2 max-md:size-11"
                @click="clearSearch"
              />
            </div>
          </div>
          <DisplayBlocks :key="tab?.key" :blocks="results.blocks" :browse="page.count ? browse : undefined" />
          <p v-if="page.count && !items.length" class="py-6 text-center text-control text-muted">{{ t('No matches', '没有匹配项') }}</p>
        </section>
        <article
          v-if="detail" :id="id + '-detail'" ref="article" data-testid="plugin-panel-detail" tabindex="0" :aria-labelledby="id + '-title'"
          class="min-w-0 flex-1 overflow-y-auto overscroll-contain focus-visible:-outline-offset-2" :class="{ 'border-l border-line pr-2 pl-5': split }"
        >
          <div class="mb-4 flex items-center gap-3 border-b border-line pb-3 [overflow-wrap:anywhere]">
            <h2 :id="id + '-title'" dir="auto" class="min-w-0 flex-1 text-base font-semibold"><PluginSpans :text="displayText(detail.spans)" :spans="detail.spans" /></h2>
            <bdi v-if="detail.meta?.length" class="max-w-[42%] rounded-md bg-surface px-2 py-1 text-ui text-muted tabular-nums"><PluginSpans :text="displayText(detail.meta)" :spans="detail.meta" /></bdi>
            <IconButton
              v-if="split" data-testid="plugin-panel-back" icon="back" :label="t('Back', '返回')"
              class="shrink-0 rounded-lg p-2 text-muted hover:bg-hover hover:text-fg max-md:p-3" @click="back"
            />
          </div>
          <DisplayBlocks :key="`${selected}:${cursor}:${detail.key}`" :blocks="detail.blocks" />
        </article>
      </div>
    </div>
  </component>
</template>
