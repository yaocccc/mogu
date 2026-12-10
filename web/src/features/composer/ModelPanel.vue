<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { Methods } from '@/protocol/types'
import type { ModelInfo } from '@/protocol/types'
import { errorMessage } from '@/protocol/errors'
import { call } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { tabMeta } from '@/stores/sessions'
import type { Tab } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import { chooseFast, chooseModel, chooseThinking } from './actions'
import { codexMultiplier, fastRow, isOnline, modelKey, previewLevels, shownSettings, sortLevels } from './models'
import { composer, loadPreview, previewKey } from './state'

/**
 * The model panel: model, thinking level and Fastmode of one tab.
 * ↑/↓ move, Enter applies the model and closes, ←/→ change the thinking
 * level, Tab switches between the enabled models and all models.
 */
const props = defineProps<{ tab: Tab }>()
const emit = defineEmits<{ close: [] }>()

const meta = computed(() => tabMeta(props.tab))
const online = computed(() => isOnline(props.tab, meta.value?.phase))
const preview = computed(() => composer.previews[previewKey(props.tab)] ?? null)

const loading = ref(false)
const failed = ref('')
const live = ref<{ scoped: ModelInfo[]; models: ModelInfo[]; current: ModelInfo | null; levels: string[] }>({ scoped: [], models: [], current: null, levels: [] })
const all = ref(false)
const busySetting = ref(false)
const cursor = ref(0)
const root = ref<HTMLElement | null>(null)

let token = 0
async function load() {
  const my = ++token
  loading.value = true
  failed.value = ''
  try {
    if (online.value) {
      const handle = props.tab.session
      const [m, l] = await Promise.all([
        call(Methods.SessionModels, { session: handle }),
        call(Methods.SessionThinkingLevels, { session: handle }).catch(() => null),
      ])
      if (my !== token) return
      live.value = { scoped: m?.scoped ?? [], models: m?.models ?? [], current: m?.current ?? null, levels: sortLevels(l?.levels ?? []) }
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

const levels = computed(() => (online.value ? (live.value.levels.length ? live.value.levels : sortLevels(['off', 'low', 'medium', 'high'])) : previewLevels(preview.value?.models, shown.value.model)))
const fast = computed(() => fastRow(shown.value.model, daemon.fast, online.value, meta.value?.fast))
const staged = computed(() => !online.value && !!(props.tab.staged.modelId || props.tab.staged.thinking))

watch(
  models,
  (list) => {
    const i = list.findIndex((m) => modelKey(m) === modelKey(shown.value.model))
    cursor.value = Math.max(0, i)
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
  if (ok && online.value) void refreshLive()
  if (ok && close) emit('close')
}

async function refreshLive() {
  try {
    const [m, l] = await Promise.all([call(Methods.SessionModels, { session: props.tab.session }), call(Methods.SessionThinkingLevels, { session: props.tab.session }).catch(() => null)])
    live.value = { scoped: m?.scoped ?? [], models: m?.models ?? [], current: m?.current ?? null, levels: sortLevels(l?.levels ?? live.value.levels) }
  } catch {
    // keep the last list
  }
}

async function level(l: string) {
  if (busySetting.value || l === shown.value.thinking) return
  busySetting.value = true
  await chooseThinking(props.tab, l)
  busySetting.value = false
}

function stepLevel(d: number) {
  const list = levels.value
  if (!list.length) return
  const i = list.indexOf(shown.value.thinking)
  void level(list[(Math.max(0, i) + d + list.length) % list.length])
}

function onKey(e: KeyboardEvent) {
  const n = models.value.length
  if (e.key === 'ArrowDown' && n) cursor.value = (cursor.value + 1) % n
  else if (e.key === 'ArrowUp' && n) cursor.value = (cursor.value - 1 + n) % n
  else if (e.key === 'ArrowRight') stepLevel(1)
  else if (e.key === 'ArrowLeft') stepLevel(-1)
  else if (e.key === 'Tab' && hasScope.value) all.value = !all.value
  else if (e.key === 'Enter' && !e.isComposing) {
    const m = models.value[cursor.value]
    if (m) void pick(m)
    else emit('close')
  } else if (e.key === 'Escape') {
    e.stopPropagation()
    emit('close')
  } else return
  e.preventDefault()
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') nextTick(() => root.value?.querySelector(`[data-index="${cursor.value}"]`)?.scrollIntoView({ block: 'nearest' }))
}

onMounted(() => {
  void load()
  nextTick(() => root.value?.focus())
})
watch(() => props.tab.id, load)

function label(m: ModelInfo) {
  return m.name && m.name !== m.id ? m.name : m.id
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
      <Spinner v-if="loading || busySetting" class="h-3 w-3 text-dim" />
      <span class="flex-1" />
      <div v-if="hasScope" class="flex rounded-control border border-line p-0.5 text-caption">
        <button class="rounded px-1.5 py-0.5" :class="!all ? 'bg-selected font-medium text-selected-fg' : 'text-muted hover:text-fg'" data-testid="scope-enabled" @click="all = false">{{ t('Enabled', '已启用') }}</button>
        <button class="rounded px-1.5 py-0.5" :class="all ? 'bg-selected font-medium text-selected-fg' : 'text-muted hover:text-fg'" data-testid="scope-all" @click="all = true">{{ t('All', '全部') }}</button>
      </div>
      <button class="rounded-control p-1 text-dim hover:bg-hover hover:text-fg" :title="t('Close', '关闭')" :aria-label="t('Close', '关闭')" @click="emit('close')">
        <Icon name="x" :size="14" />
      </button>
    </div>

    <div class="max-h-64 overflow-y-auto py-1" role="listbox" data-testid="model-list">
      <div v-if="failed" class="px-3 py-2 text-ui text-danger">{{ failed }}</div>
      <div v-else-if="!loading && !models.length" class="px-3 py-2 text-ui text-dim">
        {{ t('No models available (log in or configure models with pi on the daemon host)', '没有可用模型（请在 daemon 主机上用 pi 登录或配置模型）') }}
      </div>
      <button
        v-for="(m, i) in models"
        :key="modelKey(m) + i"
        role="option"
        :data-index="i"
        :aria-selected="i === cursor"
        class="mx-1 flex w-[calc(100%-0.5rem)] items-center gap-2 rounded-control px-2.5 py-1.5 text-left text-ui"
        :class="[i === cursor ? 'bg-selected text-selected-fg' : 'hover:bg-hover', modelKey(m) === modelKey(shown.model) && 'font-medium']"
        :disabled="busySetting"
        :data-model="m.id"
        @mouseenter="cursor = i"
        @click="pick(m)"
      >
        <Icon name="check" :size="13" :class="modelKey(m) === modelKey(shown.model) ? 'text-accent' : 'invisible'" />
        <span class="min-w-0 flex-1 truncate">{{ label(m) }}</span>
        <span class="shrink-0 font-mono text-caption font-normal text-dim">{{ m.provider }}</span>
      </button>
    </div>

    <div class="border-t border-line px-3 py-2">
      <div class="mb-1.5 text-caption font-medium uppercase tracking-wide text-muted">{{ t('Thinking', '思考档位') }}</div>
      <div class="flex flex-wrap gap-1" data-testid="thinking-levels">
        <button
          v-for="l in levels"
          :key="l"
          class="rounded-full border px-2.5 py-0.5 font-mono text-meta transition-colors"
          :class="l === shown.thinking ? 'border-accent bg-accent-soft text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg'"
          :disabled="busySetting"
          :aria-pressed="l === shown.thinking"
          :data-level="l"
          @click="level(l)"
        >
          {{ l }}
        </button>
      </div>
    </div>

    <div v-if="fast" class="border-t border-line px-3 py-2" data-testid="fastmode">
      <div class="mb-1.5 text-caption font-medium uppercase tracking-wide text-muted">Fastmode</div>
      <div class="flex flex-wrap gap-1">
        <button
          v-for="l in fast.levels"
          :key="l"
          class="rounded-full border px-2.5 py-0.5 font-mono text-meta transition-colors"
          :class="l === fast.value ? 'border-accent bg-accent-soft text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg'"
          :aria-pressed="l === fast.value"
          @click="chooseFast(l)"
        >
          {{ l }} {{ codexMultiplier(l) }}
        </button>
      </div>
    </div>

    <div class="border-t border-line px-3 py-1.5 text-caption text-dim">
      <span v-if="staged">{{ t('Applies on first send', '首次发送时生效') }} · </span>
      <span class="hidden sm:inline">{{ t('↑↓ model · Enter apply · ←→ thinking', '↑↓ 模型 · Enter 应用 · ←→ 思考档位') }}<template v-if="hasScope"> · {{ t('Tab scope', 'Tab 切换范围') }}</template></span>
    </div>
  </div>
</template>
