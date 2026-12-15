<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { Tab } from '@/stores/sessions'
import type { ModelRoute } from '@/protocol/types'
import { chooseRoute, routeLabel as oneLine } from '@/stores/routes'
import { t } from '@/lib/i18n'
import { checkModelHost, noUsableModels } from '@/lib/i18nModels'
import { loadPref, savePref } from '@/stores/prefs'
import { Icon, IconButton, Spinner } from '@/ui'
import { sortLevels, type FastRow } from './models'
import ModelOptions from './ModelOptions.vue'
import { chooseFast } from './actions'
import { cycle, focusedSetting, panelKey, settingRows, type SettingRow } from './panelNav'

const GROUP_PREF = 'modelGroup'

const props = defineProps<{ tab: Tab; routes: ModelRoute[]; status?: 'loading' | 'failed' | 'offline' | 'ready'; selected?: ModelRoute; thinking: string; fast: FastRow | null }>()
const emit = defineEmits<{ close: [] }>()
const busy = ref(false)
const cursor = ref(0)
const setting = ref<SettingRow>()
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
const valid = (id: string) => id === '' || labels.value.has(id)
// The last group used is a client preference per daemon: "" is All, null
// unset (then the selected model's backend). Switching groups saves it;
// while it is unset, so does choosing a model or closing with several
// groups shown. A saved group that is not offered right now stays saved.
const savedGroup = () => {
  const saved = loadPref<unknown>(GROUP_PREF, null, 'daemon')
  return typeof saved === 'string' ? saved : null
}
let chosen = false // the user switched groups in this panel
function restoreGroup() {
  const saved = savedGroup()
  const selected = props.selected?.backendId ?? ''
  backend.value = saved !== null && valid(saved) ? saved : valid(selected) ? selected : ''
}
function rememberGroup() {
  if (several.value && savedGroup() === null) savePref(GROUP_PREF, backend.value, 'daemon')
}
function chooseGroup(id: string) {
  backend.value = id
  chosen = true
  setting.value = undefined
  savePref(GROUP_PREF, id, 'daemon')
  root.value?.focus()
}
// The tree of All: one heading per backend in filter order, its models
// indented below. A single backend, or one group, is a flat list.
type Entry = { route: ModelRoute; index: number; heading?: undefined } | { heading: string; route?: undefined }
const rows = computed(() => backend.value || !several.value ? props.routes.filter(r => !backend.value || r.backendId === backend.value)
  : [...labels.value.keys()].flatMap(id => props.routes.filter(r => r.backendId === id)))
const entries = computed<Entry[]>(() => rows.value.flatMap((route, index) =>
  backend.value || !several.value || rows.value[index - 1]?.backendId === route.backendId
    ? [{ route, index }] : [{ heading: route.backendId }, { route, index }]))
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
const levels = computed(() => sortLevels(props.selected?.thinking ?? []))
const settings = computed(() => settingRows(levels.value, props.fast))
const focused = computed(() => focusedSetting(settings.value, setting.value))
// Follow the catalog's backends (they may arrive in steps) until the user
// picks a group here; after that only a group that disappears is replaced.
watch(() => [...labels.value.keys()].join('\n'), () => { if (!chosen || !valid(backend.value)) restoreGroup() }, { immediate: true })
watch(() => props.tab.id, () => { chosen = false; setting.value = undefined; restoreGroup() })
onBeforeUnmount(rememberGroup)
watch([rows, () => props.selected?.routeId, backend], ([list, selected, filter], [previous, oldSelection, oldFilter]) => {
  // A refresh keeps the focused model; a new group or choice focuses the
  // selected model. A focused setting row keeps its focus meanwhile.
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
  panelKey(e, {
    group: several.value ? d => chooseGroup(cycle(filters.value, backend.value, d)) : undefined,
    count: rows.value.length, settings: settings.value, cursor: cursor.value, setting: focused.value,
    move: (c, row) => { cursor.value = c; setting.value = row; root.value?.focus(); reveal() },
    pick: (i, close) => void pick(rows.value[i], '', close),
    step: (row, d) => {
      if (row === 'thinking') level(cycle(levels.value, props.thinking, d))
      else if (props.fast && !busy.value) void (props.fast.chooseNative ?? chooseFast)(cycle(props.fast.levels, props.fast.value, d))
    },
    close: () => emit('close'),
  }, e.target === root.value)
}
function level(value: string) {
  root.value?.focus()
  if (props.selected && value !== props.thinking) void pick(props.selected, value, false)
}
async function pick(r: ModelRoute, effort = '', close = true) {
  if (busy.value || !r.available) return
  busy.value = true
  try {
    if (!await chooseRoute(props.tab, r, effort)) return
    rememberGroup()
    if (close) emit('close')
  } finally { busy.value = false }
}
</script>
<template>
  <section ref="root" tabindex="-1" class="flex w-[min(92vw,24rem)] flex-col outline-none" role="dialog" :aria-label="t('Model', '模型')" data-testid="model-panel" @keydown="key">
    <header class="flex items-center gap-2 border-b border-line px-3 py-2">
      <span class="flex-1 text-caption font-semibold uppercase tracking-wide text-muted">{{ t('Next turn model', '下轮模型') }}</span>
      <Spinner v-if="busy" class="size-3" />
      <IconButton icon="x" :size="14" :aria-label="t('Close', '关闭')" class="rounded-control p-1 text-dim hover:bg-hover hover:text-fg max-md:p-2.5" @click="emit('close')" />
    </header>
    <div v-if="several" class="flex items-center gap-2 border-b border-line px-3 py-2">
      <div class="flex min-w-0 flex-1 flex-wrap gap-1" data-testid="backend-filters">
        <button v-for="id in filters" :key="id" :data-filter="id" :aria-pressed="backend === id" class="max-w-full truncate rounded-control px-2 py-0.5 text-meta text-muted transition-colors hover:bg-hover hover:text-fg aria-pressed:bg-accent-soft aria-pressed:font-medium aria-pressed:text-accent" @click="chooseGroup(id)">{{ id ? labels.get(id) : t('All', '全部') }}</button>
      </div>
      <kbd class="shrink-0 font-sans text-caption text-dim max-sm:hidden" :title="t('Tab / Shift+Tab switch groups', 'Tab / Shift+Tab 切换分组')">Tab</kbd>
    </div>
    <div role="listbox" class="max-h-64 overflow-y-auto py-1" data-testid="model-list">
      <template v-for="e in entries" :key="e.route ? e.route.routeId : 'h:' + e.heading">
        <div v-if="!e.route" role="presentation" class="truncate px-3 pb-0.5 pt-1.5 text-caption font-semibold uppercase tracking-wide text-muted" :data-heading="e.heading">{{ labels.get(e.heading) }}</div>
        <button v-else type="button" role="option" :aria-selected="e.route.routeId === selected?.routeId" :disabled="busy || !e.route.available" :data-index="e.index" :data-model="e.route.model" :data-backend="e.route.backendId" :title="oneLine(e.route.reason || e.route.model)" class="mx-1 flex w-[calc(100%-0.5rem)] items-center gap-2 rounded-control py-1.5 pr-2.5 text-left text-ui disabled:opacity-60" :class="[e.index === cursor && !focused ? 'bg-selected text-selected-fg' : 'hover:bg-hover', several && !backend ? 'pl-5' : 'pl-2.5']" @mouseenter="cursor = e.index; setting = undefined" @click="pick(e.route)">
          <Icon name="check" :size="13" class="shrink-0" :class="e.route.routeId === selected?.routeId ? 'text-accent' : 'invisible'" />
          <span class="min-w-0 flex-1"><span class="block truncate">{{ oneLine(e.route.name || e.route.model) }}</span><small v-if="!e.route.available && e.route.reason" class="block text-caption text-muted">{{ oneLine(e.route.reason) }}</small></span>
          <span class="max-w-[45%] truncate font-mono text-caption text-dim">{{ oneLine(e.route.provider) }}</span>
        </button>
      </template>
      <div v-if="unavailable || status === 'failed'" class="break-words px-3 py-2 text-ui text-muted" role="status">
        <p>{{ emptyTitle }}</p>
        <p v-if="showHostHint" class="mt-1">{{ checkModelHost() }}</p>
      </div>
    </div>
    <ModelOptions :levels="levels" :thinking="thinking" :fast="fast" :busy="busy" :staged="!tab.session" :focused="focused" @focus-row="setting = $event" @level="level" />
  </section>
</template>
