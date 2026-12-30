<script setup lang="ts">
import { computed, nextTick, ref, shallowRef } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Events, Methods, type DelegateList, type DelegateProfile, type DelegatesUpdateParams } from '@/protocol/types'
import { call } from '@/stores/connection'
import { Button, ConfirmDialog, Icon } from '@/ui'
import DelegateEditor from './DelegateEditor.vue'
import { useRemoteSettings } from './useRemoteSettings'

// Keep the exact snapshot the user acted on, independent of list invalidations.
const editor = shallowRef<{ before?: DelegateProfile }>()
const form = ref<InstanceType<typeof DelegateEditor>>()
const confirmation = shallowRef<{ title: string; message: string; confirm: string; run: () => void }>()
let returnFocus: HTMLElement | null = null
const section = ref<HTMLElement>()
const { open, generation, data, busy, saving, error, refresh, mutate } = useRemoteSettings<DelegateList>({
  load: () => call(Methods.DelegatesList),
  event: Events.DelegatesChanged,
  writeErrorPrefix: () => t('Subagent change not confirmed: ', '未能确认子会话配置更改：'),
  clearOnError: false,
  onReset: () => {
    editor.value = confirmation.value = undefined
    returnFocus = null
  },
})

function openConfirmation(dialog: { title: string; message: string; confirm: string; run: () => void }) {
  returnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  confirmation.value = {
    ...dialog,
    run: () => {
      returnFocus = null
      dialog.run()
    },
  }
}

function closeConfirmation() {
  confirmation.value = undefined
  // ConfirmDialog emits close before calling run on affirmation.
  void nextTick(() => {
    returnFocus?.focus()
    returnFocus = null
  })
}

const profiles = computed(() => {
  const list = data.value?.profiles ?? []
  const before = editor.value?.before
  return before && !list.some(p => p.name === before.name) ? [...list, before] : list
})

function confirmSwitch(proceed: () => void) {
  if (confirmation.value || saving.value) return
  if (!form.value?.dirty) return proceed()
  const current = generation.value
  openConfirmation({
    title: t('Discard changes?', '放弃更改？'),
    message: t('Leaving this profile will discard your unsaved changes.', '离开此配置将丢弃未保存的更改。'),
    confirm: t('Discard', '放弃'),
    run: () => {
      if (current === generation.value) proceed()
    },
  })
}

function edit(before?: DelegateProfile) {
  if (saving.value || (editor.value && before?.name === editor.value.before?.name)) return
  confirmSwitch(() => {
    editor.value = { before }
    void nextTick(() => {
      const active = section.value?.querySelector<HTMLButtonElement>('[aria-current="true"]')
      active?.focus({ preventScroll: true })
      active?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
    })
  })
}

function showList() {
  const name = editor.value?.before?.name
  editor.value = undefined
  void nextTick(() => {
    const buttons = section.value?.querySelectorAll<HTMLButtonElement>('[data-profile]')
    const previous = Array.from(buttons ?? []).find(b => b.dataset.profile === name)
    const target = previous ?? section.value?.querySelector('button')
    target?.focus()
  })
}

function save(change: DelegatesUpdateParams) {
  void mutate(() => call(Methods.DelegatesUpdate, change), showList)
}

function askDelete(before: DelegateProfile) {
  const current = generation.value
  const name = oneLine(before.name)
  openConfirmation({
    title: t('Delete subagent profile?', '删除子会话配置？'),
    message: t(`Delete the “${name}” profile from this daemon?`, `从当前 daemon 删除“${name}”配置？`),
    confirm: t('Delete', '删除'),
    run: () => {
      if (current === generation.value) save({ before })
    },
  })
}

function cancelEdit() {
  if (!editor.value) return false
  confirmSwitch(showList)
  return true
}
defineExpose({ cancelEdit, confirmSwitch })
</script>

<template>
  <div ref="section" class="flex min-h-full flex-col text-ui [overflow-wrap:anywhere]" :aria-busy="busy" :inert="!!confirmation">
    <div class="flex min-h-9 shrink-0 items-center justify-between gap-2">
      <h3 class="min-w-0 text-[15px] font-semibold">
        <button
          v-if="editor"
          type="button"
          data-testid="delegates-back"
          :disabled="saving"
          :title="t('Back to Subagents (Esc)', '返回子会话列表（Esc）')"
          class="-ml-1.5 inline-flex min-h-10 items-center md:min-h-9 gap-1.5 rounded-lg px-1.5 text-fg transition-colors enabled:hover:bg-hover enabled:hover:text-accent focus-visible:ring-2 focus-visible:ring-accent focus-visible:outline-none disabled:opacity-50"
          @click="cancelEdit"
        >
          <Icon name="back" :size="15" />
          <span>{{ t('Subagents', '子会话') }}</span>
        </button>
        <template v-else>{{ t('Subagents', '子会话') }}</template>
      </h3>
      <button v-if="data" type="button" class="flex min-h-10 items-center gap-1 rounded-lg px-1.5 md:min-h-9 whitespace-nowrap text-accent transition-colors enabled:hover:bg-hover enabled:hover:underline focus-visible:ring-2 focus-visible:ring-accent focus-visible:outline-none disabled:opacity-50"
        :disabled="saving || (!!editor && !editor.before)" @click="edit()">
        <Icon name="plus" :size="16" />{{ t('Add profile', '添加配置') }}
      </button>
    </div>
    <p v-if="!editor" class="my-3 text-muted">{{ t('Profiles are shared by all clients on this daemon. Changes apply to new session processes without interrupting running ones.',
      '当前 daemon 的所有客户端共享这些配置。更改在启动新会话进程时生效，不会中断运行中的进程。') }}</p>
    <p v-if="!open" class="text-dim">{{ t('Not connected', '未连接') }}</p>
    <template v-else>
      <div v-if="error" class="flex flex-wrap items-center gap-2">
        <p role="alert" class="text-warning">{{ t('Could not load subagents: ', '无法加载子会话配置：') + error }}</p>
        <Button @click="refresh()">{{ t('Retry', '重试') }}</Button>
      </div>
      <p v-if="!data && busy" role="status" class="text-dim">{{ t('Loading…', '加载中…') }}</p>
      <template v-else-if="editor">
        <div role="group" :aria-label="t('Profiles', '子会话配置')"
          class="flex shrink-0 gap-6 overflow-x-auto overscroll-x-contain border-b border-line font-mono text-control">
          <button v-for="p in profiles" :key="p.name" type="button" :aria-current="p.name === editor.before?.name"
            :disabled="saving" @click="edit(p)"
            class="h-10 shrink-0 border-b-2 px-0.5 whitespace-nowrap focus-visible:-outline-offset-2"
            :class="p.name === editor.before?.name ? 'border-accent font-semibold text-accent' : 'border-transparent text-muted hover:text-fg'">
            {{ oneLine(p.name) }}
          </button>
          <button v-if="!editor.before" type="button" aria-current="true" :disabled="saving"
            class="h-10 shrink-0 border-b-2 border-accent px-0.5 font-sans font-semibold whitespace-nowrap text-accent focus-visible:-outline-offset-2">
            {{ t('New profile', '新配置') }}
          </button>
        </div>
        <DelegateEditor ref="form" :key="editor.before?.name ?? ''" :before="editor.before" :saving="saving"
          @save="save" @cancel="cancelEdit" @remove="askDelete" />
      </template>
      <template v-else-if="data">
        <p v-if="!data.profiles.length" class="mb-3 text-muted">{{ t('No profiles yet. Choose a model and describe when to delegate to it.',
          '暂无子会话配置。请选择模型并说明何时派发任务。') }}</p>
        <ul class="mt-2 divide-y divide-line">
          <li v-for="p in data.profiles" :key="p.name" class="flex flex-wrap items-center gap-x-3 gap-y-1 py-3">
            <div class="min-w-0 flex-1 basis-52 space-y-1">
              <h4 class="font-medium">{{ oneLine(p.name) }}</h4>
              <p>{{ oneLine(p.description) }}</p>
              <p class="text-xs text-muted">{{ [p.backend, p.model, p.thinking].filter(Boolean).map(oneLine).join(' · ') }}</p>
            </div>
            <div class="flex gap-1">
              <Button :disabled="saving" :data-profile="p.name" :aria-label="t('Edit ', '编辑 ') + oneLine(p.name)" @click="edit(p)">{{ t('Edit', '编辑') }}</Button>
              <Button variant="danger" :disabled="saving" :aria-label="t('Delete ', '删除 ') + oneLine(p.name)" @click="askDelete(p)">{{ t('Delete', '删除') }}</Button>
            </div>
          </li>
        </ul>
      </template>
    </template>
  </div>
  <ConfirmDialog v-if="confirmation" v-bind="confirmation" @close="closeConfirmation" />
</template>
