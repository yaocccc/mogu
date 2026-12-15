<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { Methods, type ModelInfo } from '@/protocol/types'
import { errorMessage } from '@/protocol/errors'
import { call } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { tabMeta, type Tab } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { checkModelHost, noUsableModels } from '@/lib/i18nModels'
import { usePref } from '@/stores/prefs'
import { Icon, IconButton, Spinner } from '@/ui'
import ModelOptions from './ModelOptions.vue'
import { chooseFast, chooseModel, chooseThinking } from './actions'
import { cycle, focusedSetting, panelKey, settingRows, type SettingRow } from './panelNav'
import { fastRow, isOnline, modelKey, previewLevels, shownSettings, sortLevels } from './models'
import { composer, loadPreview, previewKey } from './state'

/**
 * The model panel: model, thinking level and Fastmode of one tab.
 * Keys as in panelNav; Tab switches between the enabled models and all
 * models, and the last scope used is remembered on this client.
 */
const props = defineProps<{ tab: Tab }>()
const emit = defineEmits<{ close: [] }>()

const meta = computed(() => tabMeta(props.tab))
const online = computed(() => isOnline(props.tab, meta.value?.phase))
const preview = computed(() => composer.previews[previewKey(props.tab)] ?? null)

const loading = ref(false)
const failed = ref('')
const live = ref<{ scoped: ModelInfo[]; models: ModelInfo[]; current: ModelInfo | null; levels: string[] }>({ scoped: [], models: [], current: null, levels: [] })
const all = usePref('modelScopeAll', false, v => typeof v === 'boolean')
const busySetting = ref(false)
const cursor = ref(0)
const setting = ref<SettingRow>()
const root = ref<HTMLElement | null>(null)

let token = 0
async function load() {
  const my = ++token
  loading.value = true
  failed.value = ''
  try {
    if (online.value) {
      await refreshLive(my)
    } else {
      const v = await loadPreview(props.tab, true)
      if (my !== token) return
      if (!v) failed.value = t('Models are unavailable', '无法获取模型')
    }
  } catch (e) {
    if (my === token) failed.value = errorMessage(e)
  } finally {
    if (my === token) loading.value = false
  }
}

const shown = computed(() => shownSettings(online.value ? { model: live.value.current ?? meta.value?.model, thinking: meta.value?.thinking } : meta.value, preview.value, props.tab.staged))

const enabled = computed<ModelInfo[]>(() => (online.value ? live.value.scoped : (preview.value?.models ?? [])))
const everything = computed<ModelInfo[]>(() => (online.value ? live.value.models : (preview.value?.available ?? [])))
const hasScope = computed(() => enabled.value.length > 0 && everything.value.length > enabled.value.length)
const models = computed<ModelInfo[]>(() => {
  if (all.value && everything.value.length) return everything.value
  return enabled.value.length ? enabled.value : everything.value
})

const levels = computed(() => online.value ? live.value.levels
  : previewLevels([...enabled.value, ...everything.value], shown.value.model))
const fast = computed(() => fastRow(shown.value.model, daemon.fast, online.value, meta.value?.fast))
const staged = computed(() => !online.value && !!(props.tab.staged.modelId || props.tab.staged.thinking))

const settings = computed(() => settingRows(levels.value, fast.value))
const focused = computed(() => focusedSetting(settings.value, setting.value))

watch(
  models,
  (list, previous) => {
    // A refresh keeps the focused model; otherwise the current one.
    const was = previous?.[cursor.value]
    const kept = was ? list.findIndex((m) => modelKey(m) === modelKey(was)) : -1
    cursor.value = kept >= 0 ? kept : Math.max(0, list.findIndex((m) => modelKey(m) === modelKey(shown.value.model)))
  },
  { immediate: true },
)

async function pick(m: ModelInfo, close = true) {
  if (busySetting.value) return
  if (modelKey(m) === modelKey(shown.value.model)) {
    if (close) emit('close')
    return
  }
  busySetting.value = true
  const ok = await chooseModel(props.tab, m)
  busySetting.value = false
  if (ok && online.value) void refreshLive().catch(() => {}) // keep the previous list on failure
  if (ok && close) emit('close')
}

async function refreshLive(request?: number) {
  const session = props.tab.session
  const [models, levels] = await Promise.all([
    call(Methods.SessionModels, { session }),
    call(Methods.SessionThinkingLevels, { session }).catch(() => null),
  ])
  if (request !== undefined && request !== token) return
  live.value = {
    scoped: models?.scoped ?? [],
    models: models?.models ?? [],
    current: models?.current ?? null,
    levels: sortLevels(levels?.levels ?? []),
  }
}

async function level(l: string) {
  root.value?.focus()
  if (busySetting.value || l === shown.value.thinking) return
  busySetting.value = true
  await chooseThinking(props.tab, l)
  busySetting.value = false
}

// Switching scope returns focus to the list, so Space applies at once.
function setScope(value: boolean) {
  all.value = value
  setting.value = undefined
  root.value?.focus()
}

function onKey(e: KeyboardEvent) {
  panelKey(e, {
    group: hasScope.value ? () => setScope(!all.value) : undefined,
    count: models.value.length, settings: settings.value, cursor: cursor.value, setting: focused.value,
    move: (c, row) => {
      cursor.value = c
      setting.value = row
      root.value?.focus()
      nextTick(() => root.value?.querySelector(`[data-index="${cursor.value}"]`)?.scrollIntoView?.({ block: 'nearest' }))
    },
    pick: (i, close) => void pick(models.value[i], close),
    step: (row, d) => {
      const f = fast.value
      if (row === 'thinking') void level(cycle(levels.value, shown.value.thinking, d))
      else if (f && !busySetting.value) void (f.chooseNative ?? chooseFast)(cycle(f.levels, f.value, d))
    },
    close: () => emit('close'),
  }, e.target === root.value)
}

onMounted(() => {
  void load()
  nextTick(() => root.value?.focus())
})
watch(() => props.tab.id, load)

function label(m: ModelInfo) {
  return m.name || m.id
}
</script>

<template>
  <div
    ref="root"
    tabindex="-1"
    class="flex w-[min(92vw,24rem)] flex-col outline-none"
    data-testid="model-panel"
    role="dialog"
    :aria-label="t('Model', '模型')"
    @keydown="onKey"
  >
    <div class="flex items-center gap-2 border-b border-line px-3 py-2">
      <span class="text-caption font-semibold uppercase tracking-wide text-muted">{{ t('Model', '模型') }}</span>
      <Spinner v-if="loading || busySetting" class="h-3 w-3" />
      <span class="flex-1" />
      <div v-if="hasScope" class="flex gap-0.5 text-caption" :title="t('Tab switches the scope', 'Tab 切换范围')">
        <button class="rounded-control px-1.5 py-0.5 transition-colors max-md:px-2.5 max-md:py-1.5" :class="!all ? 'bg-accent-soft font-medium text-accent' : 'text-muted hover:bg-hover hover:text-fg'" data-testid="scope-enabled" @click="setScope(false)">{{ t('Enabled', '已启用') }}</button>
        <button class="rounded-control px-1.5 py-0.5 transition-colors max-md:px-2.5 max-md:py-1.5" :class="all ? 'bg-accent-soft font-medium text-accent' : 'text-muted hover:bg-hover hover:text-fg'" data-testid="scope-all" @click="setScope(true)">{{ t('All', '全部') }}</button>
      </div>
      <IconButton icon="x" :size="14" :label="t('Close', '关闭')" class="rounded-control p-1 text-dim hover:bg-hover hover:text-fg max-md:p-2.5" @click="emit('close')" />
    </div>

    <div class="max-h-[min(16rem,calc(var(--mg-viewport-height)*0.4))] overflow-y-auto overscroll-contain py-1" role="listbox" data-testid="model-list">
      <div v-if="failed || !models.length" class="break-words px-3 py-2 text-ui text-muted" role="status">
        <p>{{ loading ? t('Loading models…', '正在加载模型…') : failed || noUsableModels() }}</p>
        <p v-if="!loading" class="mt-1">{{ checkModelHost() }}</p>
      </div>
      <button
        v-for="(m, i) in models"
        :key="modelKey(m) + i"
        role="option"
        :data-index="i"
        :aria-selected="i === cursor"
        class="mx-1 flex w-[calc(100%-0.5rem)] items-center gap-2 rounded-control px-2.5 py-1.5 text-left text-ui max-md:py-2.5"
        :class="[i === cursor && !focused ? 'bg-selected text-selected-fg' : 'hover:bg-hover', modelKey(m) === modelKey(shown.model) && 'font-medium']"
        :disabled="busySetting"
        :data-model="m.id"
        @mouseenter="cursor = i; setting = undefined"
        @click="pick(m)"
      >
        <Icon name="check" :size="13" :class="modelKey(m) === modelKey(shown.model) ? 'text-accent' : 'invisible'" />
        <span class="min-w-0 flex-1 truncate">{{ label(m) }}</span>
        <span class="shrink-0 font-mono text-caption font-normal text-dim">{{ m.provider }}</span>
      </button>
    </div>

    <ModelOptions :levels="levels" :thinking="shown.thinking" :fast="fast" :busy="busySetting" :staged="staged" :focused="focused" @focus-row="setting = $event" @level="level" />
  </div>
</template>
