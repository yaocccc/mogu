<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import type { ModelRoute } from '@/protocol/types'
import { chooseRoute, routeLabel as oneLine } from '@/stores/routes'
import { t } from '@/lib/i18n'
import { checkModelHost, noUsableModels } from '@/lib/i18nModels'
import { listStep } from '@/ui/keys'
import { Icon, IconButton, Spinner } from '@/ui'
import type { FastRow } from './models'
import ModelOptions from './ModelOptions.vue'

const props = defineProps<{ tab: Tab; routes: ModelRoute[]; status?: 'loading' | 'failed' | 'offline' | 'ready'; selected?: ModelRoute; thinking: string; fast: FastRow | null }>()
const emit = defineEmits<{ close: [] }>()
const busy = ref(false)
const cursor = ref(0)
const root = ref<HTMLElement>()
const backend = ref('') // empty = all
const labels = computed(() => {
  const names = new Map(props.routes.map(r => [r.backendId, oneLine(r.backendName) || oneLine(r.backendId)]))
  const seen = new Set<string>(), duplicates = new Set<string>()
  for (const name of names.values()) { if (seen.has(name)) duplicates.add(name); seen.add(name) }
  for (const [id, name] of names) if (duplicates.has(name)) names.set(id, `${name} (${oneLine(id)})`)
  return names
})
const filters = computed(() => ['', ...labels.value.keys()])
const several = computed(() => labels.value.size > 1)
const rows = computed(() => backend.value ? props.routes.filter(r => r.backendId === backend.value) : props.routes)
const unavailable = computed(() => !rows.value.some(r => r.available))
const emptyTitle = computed(() => {
  if (props.status === 'offline') return t('Daemon disconnected', 'daemon 已断开')
  if (props.status === 'loading') return t('Loading models…', '正在加载模型…')
  if (props.status === 'failed') return t('Could not load models', '无法加载模型')
  if (several.value && backend.value && props.routes.some(r => r.available)) {
    return t('No usable models for this backend. Choose All or another backend.', '当前后端没有可用模型，请选择全部或其他后端。')
  }
  return noUsableModels()
})
const showHostHint = computed(() => props.status !== 'offline' && props.status !== 'loading' &&
  (props.status === 'failed' || !props.routes.some(r => r.available)))
const levels = computed(() => props.selected?.thinking ?? [])
watch(() => props.selected?.routeId, () => { backend.value = props.selected?.backendId ?? '' }, { immediate: true })
watch(labels, names => { if (!names.has(backend.value)) backend.value = '' })
watch([rows, () => props.selected?.routeId, backend], ([list, selected, filter], [previous, oldSelection, oldFilter]) => {
  // Preserve keyboard navigation while the refreshed catalog arrives.
  const focused = filter === oldFilter && selected === oldSelection ? previous?.[cursor.value]?.routeId : undefined
  const index = focused ? list.findIndex(r => r.routeId === focused) : -1
  cursor.value = index >= 0 ? index : Math.max(0, list.findIndex(r => r.routeId === selected))
  reveal()
}, { immediate: true })
function reveal() {
  nextTick(() => root.value?.querySelector(`[data-index="${cursor.value}"]`)?.scrollIntoView?.({ block: 'nearest' }))
}
onMounted(() => root.value?.focus())
function key(e: KeyboardEvent) {
  const n = rows.value.length
  const step = listStep(e)
  if (e.key === 'Escape') { e.stopPropagation(); emit('close') }
  else if (e.key === 'Tab' && several.value) {
    const list = filters.value
    backend.value = list[(list.indexOf(backend.value) + (e.shiftKey ? -1 : 1) + list.length) % list.length]
    root.value?.focus()
  } else if (step && n) {
    cursor.value = (cursor.value + step + n) % n
    root.value?.focus(); reveal()
  } else if (e.key === 'Enter' && !e.isComposing && e.target === root.value && n) void pick(rows.value[cursor.value])
  else if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && levels.value.length) {
    const list = levels.value
    level(list[(Math.max(0, list.indexOf(props.thinking)) + (e.key === 'ArrowLeft' ? -1 : 1) + list.length) % list.length])
  } else return
  e.preventDefault()
}
function level(value: string) {
  if (props.selected && value !== props.thinking) void pick(props.selected, value, false)
}
async function pick(r: ModelRoute, effort = '', close = true) {
  if (busy.value || !r.available) return
  busy.value = true
  try { if (await chooseRoute(props.tab, r, effort) && close) emit('close') } finally { busy.value = false }
}
</script>
<template>
  <section ref="root" tabindex="-1" class="flex w-[min(92vw,24rem)] flex-col outline-none" role="dialog" :aria-label="t('Model', '模型')" data-testid="model-panel" @keydown="key">
    <header class="flex items-center gap-2 border-b border-line px-3 py-2">
      <span class="flex-1 text-caption font-semibold uppercase tracking-wide text-muted">{{ t('Next turn model', '下轮模型') }}</span>
      <Spinner v-if="busy" class="size-3" />
      <IconButton icon="x" :size="14" :aria-label="t('Close', '关闭')" class="rounded-control p-1 text-dim hover:bg-hover hover:text-fg max-md:p-2.5" @click="emit('close')" />
    </header>
    <div v-if="several" class="flex flex-wrap gap-1 border-b border-line px-3 py-2" data-testid="backend-filters">
      <button v-for="id in filters" :key="id" :data-filter="id" :aria-pressed="backend === id" class="max-w-full truncate rounded-control px-2 py-0.5 text-meta text-muted hover:bg-hover aria-pressed:bg-selected aria-pressed:font-medium aria-pressed:text-selected-fg" @click="backend = id; root?.focus()">{{ id ? labels.get(id) : t('All', '全部') }}</button>
    </div>
    <div role="listbox" class="max-h-64 overflow-y-auto py-1" data-testid="model-list">
      <button v-for="(r, i) in rows" :key="r.routeId" type="button" role="option" :aria-selected="r.routeId === selected?.routeId" :disabled="busy || !r.available" :data-index="i" :data-model="r.model" :data-backend="r.backendId" :title="oneLine(r.reason || r.model)" class="mx-1 flex w-[calc(100%-0.5rem)] items-center gap-2 rounded-control px-2.5 py-1.5 text-left text-ui disabled:opacity-60" :class="i === cursor ? 'bg-selected text-selected-fg' : 'hover:bg-hover'" @mouseenter="cursor = i" @click="pick(r)">
        <Icon name="check" :size="13" class="shrink-0" :class="r.routeId === selected?.routeId ? 'text-accent' : 'invisible'" />
        <span class="min-w-0 flex-1"><span class="block truncate">{{ oneLine(r.name || r.model) }}</span><small v-if="!r.available && r.reason" class="block text-caption text-muted">{{ oneLine(r.reason) }}</small></span>
        <span class="max-w-[45%] truncate font-mono text-caption text-dim">{{ several && !backend ? labels.get(r.backendId) : oneLine(r.provider) }}</span>
      </button>
      <div v-if="unavailable || status === 'failed'" class="break-words px-3 py-2 text-ui text-muted" role="status">
        <p>{{ emptyTitle }}</p>
        <p v-if="showHostHint" class="mt-1">{{ checkModelHost() }}</p>
      </div>
    </div>
    <ModelOptions :levels="levels" :thinking="thinking" :fast="fast" :busy="busy" :staged="!tab.session" :scope-hint="several ? t('Tab backend', 'Tab 切换后端') : ''" @level="level" />
  </section>
</template>
