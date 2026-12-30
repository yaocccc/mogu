<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { cleanText, oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { errorMessage } from '@/protocol/errors'
import { Methods, type DelegateProfile, type DelegatesUpdateParams, type ModelRoute } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { checkModelHost, disambiguateLabels, noUsableModels } from '@/stores/routes'
import { activeTab } from '@/stores/sessions'
import { chatCwd } from '@/stores/workspace'
import { Button, Icon } from '@/ui'

const props = defineProps<{ before?: DelegateProfile; saving: boolean }>()
const emit = defineEmits<{ save: [change: DelegatesUpdateParams]; cancel: []; remove: [before: DelegateProfile] }>()
const before = props.before
const generation = connection.generation
const cwd = activeTab.value?.cwd || chatCwd() || undefined
const initialName = oneLine(before?.name)
const initialDescription = cleanText(before?.description)
const name = ref(initialName)
const nameBlurred = ref(false)
const description = ref(initialDescription)
const descriptionEl = ref<HTMLTextAreaElement>()
const backend = ref(before?.backend ?? '')
const routeId = ref('')
const thinking = ref(before?.thinking ?? '')
const catalog = ref<ModelRoute[]>([])
const routes = computed(() => catalog.value.filter(r => r.available && r.backendId && r.model))
const loading = ref(false)
const error = ref('')
const backends = computed(() => disambiguateLabels(routes.value.map(r => [r.backendId, r.backendName])))
const models = computed(() => routes.value.filter(r => r.backendId === backend.value))
const qualified = (r: ModelRoute) => r.provider ? `${r.provider}/${r.model}` : r.model
const route = computed(() => models.value.find(r => r.routeId === routeId.value))

// The daemon resolves both spellings together, before checking availability.
// A null entry means that more than one route matches the same spelling.
const byName = computed(() => {
  const names = new Map<string, ModelRoute | null>()
  for (const r of catalog.value) {
    if (r.backendId !== backend.value) continue
    for (const id of r.provider ? [r.model, qualified(r)] : [r.model]) {
      names.set(id, names.has(id) ? null : r)
    }
  }
  return names
})
const modelLabels = computed(() => {
  const labels = models.value.map(r => oneLine(qualified(r)))
  // IDs may contain any separator. Check the displayed text, not just the raw IDs.
  if (new Set(labels).size === labels.length) return labels
  return models.value.map((r, i) => `${i + 1}. ${oneLine(r.model)}${r.provider ? ` (${oneLine(r.provider)})` : ''}`)
})
const savedModel = computed(() => {
  const r = route.value
  if (!r) return
  if (before && before.backend === backend.value && byName.value.get(before.model) === r) return before.model
  return [qualified(r), r.model].find(id => byName.value.get(id) === r)
})
const levels = computed(() => route.value?.thinking ?? [])
const validName = computed(() => /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(name.value))
const showNameError = computed(() => !validName.value && (!!name.value || nameBlurred.value))
const validThinking = computed(() => !thinking.value || levels.value.includes(thinking.value))
const valid = computed(() => validName.value && !!description.value.trim() && !!savedModel.value && validThinking.value)

// Preview defaults (including qualification of bare IDs) are not user edits.
const initialBackend = ref(backend.value)
const initialRouteId = ref(routeId.value)
const dirty = computed(() => name.value !== initialName || description.value !== initialDescription ||
  backend.value !== initialBackend.value || routeId.value !== initialRouteId.value || thinking.value !== (before?.thinking ?? ''))
defineExpose({ dirty })

// The preview belongs to this editor only. Closing it or changing connections
// unmounts the form, so a late reply cannot populate the next draft.
async function load() {
  loading.value = true
  error.value = ''
  try {
    const preview = await call(Methods.ModelsPreview, { cwd })
    catalog.value = preview.routes ?? []
    if (!routes.value.length) error.value = noUsableModels() + '. ' + checkModelHost()
    else if (!before) {
      backend.value = routes.value[0].backendId
      routeId.value = routes.value[0].routeId
    } else {
      const original = byName.value.get(before.model)
      if (original?.available) routeId.value = original.routeId
    }
    initialBackend.value = backend.value
    initialRouteId.value = routeId.value
  } catch (e) {
    error.value = t('Could not load models: ', '无法加载模型：') + oneLine(errorMessage(e))
  } finally {
    loading.value = false
  }
}

onMounted(load)

const control = 'block w-full min-w-0 rounded-lg border border-line-strong bg-elevated pl-2.5 md:pl-3 focus:border-accent focus:ring-2 focus:ring-accent/15 focus:outline-none'
const selectClass = `${control} h-10.5 appearance-none truncate pr-8 font-mono`

function onNameEnter(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return
  e.preventDefault() // Don't submit the whole profile from a single-line field.
  descriptionEl.value?.focus()
}

function save() {
  const model = savedModel.value
  if (props.saving || !valid.value || !model || generation !== connection.generation) return
  const after: DelegateProfile = {
    name: name.value, backend: backend.value, model,
    description: before && description.value === initialDescription ? before.description : description.value.trim(),
  }
  if (thinking.value) after.thinking = thinking.value
  emit('save', before ? { before, after, cwd } : { after, cwd })
}
</script>

<template>
  <form class="flex flex-1 flex-col pt-4 text-control md:pt-5" @submit.prevent="save">
    <fieldset :disabled="saving" class="mx-0.5 grid min-w-0 grid-cols-[minmax(3.875rem,max-content)_minmax(0,1fr)] gap-x-3 gap-y-3.5
      md:grid-cols-[6.25rem_minmax(0,1fr)]">
      <label for="delegate-name" class="pt-2.5 text-muted">{{ t('Name', '名称') }}</label>
      <div>
        <input id="delegate-name" v-model="name" name="name" type="text" required spellcheck="false" autocapitalize="none" autocomplete="off"
          :aria-invalid="showNameError" :aria-describedby="showNameError ? 'delegate-name-hint' : undefined" @blur="nameBlurred = true"
          @keydown.enter="onNameEnter" :class="control" class="h-10.5 pr-3 font-mono" />
        <p v-if="showNameError" id="delegate-name-hint" role="alert" class="mt-2 text-xs text-warning">
          {{ t('Start with a letter or digit. Use 1–128 English letters, digits, dots, hyphens or underscores.',
            '限 1–128 个英文字母、数字、点、连字符或下划线，以字母或数字开头。') }}
        </p>
      </div>
      <label for="delegate-description" class="pt-2.5 text-muted">{{ t('Description', '描述') }}</label>
      <div>
        <textarea id="delegate-description" ref="descriptionEl" v-model="description" name="description" required rows="4"
          aria-describedby="delegate-description-hint" :placeholder="t('When should the agent delegate to this subagent?', '例如：需要独立审查代码改动时使用。')"
          :class="control" class="h-26.5 resize-y py-2.5 pr-2.5 leading-[1.8] md:pr-3" />
        <p id="delegate-description-hint" class="mt-2 text-xs text-muted">
          {{ t('Only the parent uses this to select a profile. It isn’t sent to the subagent.', '仅供父会话选择，不注入子会话。') }}
        </p>
        <p v-if="description && !description.trim()" role="alert" class="text-warning">{{ t('Enter a description.', '请填写描述。') }}</p>
      </div>
      <hr class="col-span-full my-0.5 border-line md:my-1" />
      <p v-if="loading" role="status" class="col-span-full text-muted">{{ t('Loading models…', '正在加载模型…') }}</p>
      <div v-else-if="error" class="col-span-full flex flex-wrap items-center gap-2">
        <p role="alert" class="text-warning">{{ error }}</p>
        <Button @click="load">{{ t('Retry', '重试') }}</Button>
      </div>
      <template v-else>
        <label for="delegate-backend" class="self-center text-muted">{{ t('Backend', '后端') }}</label>
        <div class="relative">
          <select id="delegate-backend" v-model="backend" name="backend" :class="selectClass"
            @change="routeId = models[0]?.routeId ?? ''; thinking = ''">
            <option v-if="!backends.has(backend)" disabled :value="backend">{{ oneLine(backend) }}</option>
            <option v-for="[id, label] in backends" :key="id" :value="id">{{ label }}</option>
          </select>
          <Icon name="chevron-down" class="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 text-muted" />
        </div>
        <label for="delegate-model" class="self-center text-muted">{{ t('Model', '模型') }}</label>
        <div class="relative">
          <select id="delegate-model" v-model="routeId" name="model" :disabled="!models.length" :class="selectClass" @change="thinking = ''">
            <option v-if="!route" disabled value="">{{ oneLine(before?.model) }}</option>
            <option v-for="(r, i) in models" :key="r.routeId" :value="r.routeId">{{ modelLabels[i] }}</option>
          </select>
          <Icon name="chevron-down" class="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 text-muted" />
        </div>
        <label for="delegate-thinking" class="self-center text-muted">{{ t('Thinking', '思考档位') }}</label>
        <div class="relative">
          <select id="delegate-thinking" v-model="thinking" name="thinking" :disabled="!levels.length && !thinking" :class="selectClass">
            <option value="">{{ t('Default', '默认') }}</option>
            <option v-if="!validThinking" disabled :value="thinking">{{ oneLine(thinking) }}</option>
            <option v-for="level in levels" :key="level" :value="level">{{ oneLine(level) }}</option>
          </select>
          <Icon name="chevron-down" class="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 text-muted" />
        </div>
        <p v-if="route && !savedModel" role="alert" class="col-span-full text-warning">
          {{ t('This model ID is ambiguous. Choose a different model.', '此模型标识不唯一，请选择其他模型。') }}
        </p>
        <p v-else-if="!route || !validThinking" role="alert" class="col-span-full text-warning">
          {{ t('The saved combination is unavailable. Choose an available backend, model and thinking level.', '原配置不可用，请重新选择后端、模型和思考档位。') }}
        </p>
      </template>
    </fieldset>
    <p class="mt-auto flex items-center gap-1.5 pt-3 pb-4 text-xs text-muted md:pb-4.5">
      <Icon name="clock" :size="14" />{{ t('Takes effect the next time a session process starts.', '下次启动会话进程时生效') }}
    </p>
    <div class="flex flex-wrap items-center justify-end gap-1 border-t border-line pt-3 md:gap-2 md:pt-4">
      <button v-if="before" type="button" :disabled="saving" class="mr-auto flex min-h-10 items-center gap-1 px-0.5 text-ui text-muted hover:text-danger md:min-h-9"
        @click="emit('remove', before)">
        <Icon name="trash" />{{ t('Delete profile', '删除配置') }}
      </button>
      <Button variant="ghost" class="min-h-10.5 md:min-h-9.5" :disabled="saving" @click="emit('cancel')">{{ t('Cancel', '取消') }}</Button>
      <Button type="submit" variant="primary" class="min-h-10.5 min-w-21.5 md:min-h-9.5" :disabled="saving || !valid">
        {{ saving ? t('Saving…', '保存中…') : t('Save', '保存') }}
      </Button>
    </div>
  </form>
</template>
