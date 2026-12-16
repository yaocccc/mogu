<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { isUnknownOutcome } from '@/protocol/errors'
import { Methods, type PluginCard } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { bindingKey } from '@/stores/routes'
import { activeTab, setDraft } from '@/stores/sessions'
import { toast, ui } from '@/stores/ui'
import { browsing, pinned } from '@/stores/workspace'
import { Icon, IconButton } from '@/ui'
import { attachmentsOf } from '../composer/state'
import SidebarRowAction from '../sidebar/SidebarRowAction.vue'
import { useHoldMenu } from '../sidebar/holdMenu'
import { pluginRows } from './cards'
import PluginSpans from './PluginSpans.vue'
import { sidebarLines, styledSpans } from './spans'

const props = defineProps<{ card: PluginCard; sidebar?: boolean }>()
const list = ref<HTMLUListElement>()
const holdMenu = useHoldMenu()
const pending = reactive(new Set<string>())
const owner = computed(() => props.sidebar ? pinned.value : null)
const transport = computed(() => owner.value ? owner.value.call : connection.state === 'open' ? call : undefined)

const actions = computed(() => {
  const info = props.sidebar ? browsing.value.info : daemon.info
  return pluginRows(props.card, info?.features?.includes('pluginActionsV1') === true) ?? []
})
const checklist = computed(() => actions.value.length > 0 && actions.value.every(row => row.checked !== undefined))
const sidebarList = computed(() => props.sidebar && props.card.checklist === true)

const text = computed(() => plainLines(props.card.text))
const spans = computed(() => styledSpans(text.value, props.card.spans))

// A toggle deliberately rotates its action ID. Preserve keyboard focus only
// across this one row's replacement, never across a host or tab switch.
let restoreFocus: (() => boolean) | undefined
watch([actions, () => pending.size], () => {
  if (restoreFocus?.()) restoreFocus = undefined
}, { flush: 'post' })

async function activate(id: string, event: MouseEvent, remove = false) {
  restoreFocus = undefined
  const send = transport.value
  const row = actions.value.find(a => a.id === id)
  if (!send || pending.has(id) || !row || (!remove && row.readOnly)) return
  const actionId = remove ? row.deleteActionId : row.id
  if (!actionId) return
  const host = owner.value
  const generation = connection.generation
  const current = () => owner.value === host && (host ? host.call === send : connection.generation === generation)
  const tab = activeTab.value
  const key = bindingKey(tab)
  const cwd = tab?.cwd
  const logical = tab?.logicalId
  // Keep the draft untouched while the action runs. A reply cannot insert
  // into a different host or replace typing, even after the text was erased.
  let edited = !!tab?.draft || !!attachmentsOf(tab?.id).length
  const stop = watch(() => tab?.draft, () => { edited = true }, { flush: 'sync', once: true })
  if (event.detail === 0 && event.currentTarget === document.activeElement && row.checked !== undefined) {
    const before = actions.value
    const i = before.indexOf(row)
    const button = event.currentTarget
    const until = Date.now() + 5000
    restoreFocus = () => {
      const focused = document.activeElement
      if (Date.now() > until || !current() || tab !== activeTab.value || !list.value?.isConnected ||
          (focused !== document.body && focused !== button)) return true
      const after = actions.value
      if (after[i]?.id === id) {
        if (!pending.has(id) && button instanceof HTMLElement) button.focus()
        return false
      }
      const remaining = before.filter(a => a !== row)
      if (remove && remaining.length === after.length && remaining.every((a, j) => a.id === after[j].id)) {
        list.value.children[Math.min(i, after.length - 1)]?.querySelector<HTMLElement>('[role="checkbox"]:not([disabled])')?.focus()
      } else if (!remove && before.length === after.length && after[i]?.text === row.text &&
          after[i].checked === !row.checked && before.every((a, j) => i === j || a.id === after[j].id)) {
        list.value.children[i]?.querySelector<HTMLElement>('[role="checkbox"]:not([disabled])')?.focus()
      }
      return true
    }
  }
  pending.add(id)
  try {
    const result = await send(Methods.PluginsAct, { cardId: props.card.id, actionId })
    if (!current()) return
    const editor = plainLines(result.editor)
    if (editor) {
      if (host || !tab || tab !== activeTab.value || bindingKey(tab) !== key || tab.cwd !== cwd ||
          tab.logicalId !== logical || edited || tab.draft || attachmentsOf(tab.id).length) {
        toast('warning', t('Plugin result not inserted. Check the draft and session.', '未填入插件结果，请检查草稿和当前会话。'))
        return
      }
      setDraft(tab.id, editor)
      ui.inputFocus++
    }
    const message = oneLine(result.notify)
    if (message) toast('info', message)
  } catch (e) {
    if (current()) toast('warning', isUnknownOutcome(e)
      ? t('Plugin action outcome unknown. No retry.', '插件操作结果未知，未重试。')
      : t('Plugin action failed or expired. No retry.', '插件操作失败或已失效，未重试。'))
  } finally {
    stop()
    pending.delete(id)
  }
}
</script>

<template>
  <slot name="heading" :checklist="checklist" />
  <template v-if="!actions.length">
    <slot v-if="!spans">{{ text }}</slot>
    <p v-else-if="sidebar" class="pl-3 pr-2.5 text-meta text-muted" data-testid="plugin-sidebar-text">
      <span v-for="(line, i) in sidebarLines(spans)" :key="i" class="block truncate whitespace-pre" :title="line.text">
        <PluginSpans :text="line.text || '\u00a0'" :spans="line.spans" />
      </span>
    </p>
    <p v-else class="whitespace-pre-wrap [overflow-wrap:anywhere]"><PluginSpans :text="text" :spans="spans" /></p>
  </template>
  <ul v-else ref="list" class="min-w-0" :class="[sidebarList && 'space-y-px', sidebar && !checklist && 'pl-3 pr-1']" data-testid="plugin-actions" :aria-label="oneLine(card.title)">
    <li v-for="(row, index) in actions" :key="row.id" class="min-w-0">
      <div
        v-if="row.checked !== undefined"
        v-bind="sidebarList && narrow && row.deleteActionId ? holdMenu : {}"
        class="min-w-0 rounded-control"
        :class="[
          sidebarList ? 'group relative' : ['group/task flex items-center', row.deleteActionId && 'pr-1'],
          (!row.readOnly || row.deleteActionId) && transport && 'hover:bg-hover',
        ]"
      >
        <button
          type="button" role="checkbox" data-testid="plugin-check"
          class="touch-manipulation rounded-control enabled:cursor-pointer focus-visible:outline-2 focus-visible:outline-accent"
          :class="[
            sidebarList ? 'mg-sidebar-entry gap-2' : 'flex min-h-7 min-w-0 flex-1 items-center gap-2 py-0.5 text-left text-ui leading-5 max-md:min-h-11 max-md:text-sm',
            sidebar && !sidebarList && 'px-2', row.readOnly ? 'disabled:opacity-100' : 'disabled:opacity-50',
          ]"
          :aria-checked="row.checked" :aria-label="row.text" :title="row.text" :aria-busy="pending.has(row.id)"
          :disabled="row.readOnly || !transport || pending.has(row.id)" @click.stop="activate(row.id, $event)"
        >
          <span
            v-if="sidebarList" aria-hidden="true" class="grid size-4 shrink-0 place-items-center rounded border"
            :class="row.checked ? 'border-transparent bg-(--mg-sidebar-blue) text-white max-md:bg-(--mg-sidebar-blue)/20 max-md:text-(--mg-sidebar-blue)' : 'border-muted'"
          >
            <Icon v-if="row.checked" name="check" :size="13" :stroke="2.6" />
          </span>
          <span
            v-else aria-hidden="true" class="mx-px size-3.5 shrink-0 rounded-[3px] border border-current p-0.5"
            :class="row.checked ? 'text-task-check' : 'text-dim'"
          >
            <span v-if="row.checked" class="block size-full rounded-[1px] bg-current" />
          </span>
          <span class="min-w-0 flex-1 [overflow-wrap:anywhere]" :class="[sidebarList ? 'truncate' : sidebar && 'md:truncate', row.checked ? ['text-dim', !sidebarList && 'line-through'] : 'text-fg']" dir="auto">
            <PluginSpans :text="row.text" :spans="row.spans" :completed="row.checked" />
          </span>
        </button>
        <SidebarRowAction
          v-if="row.deleteActionId && sidebarList && narrow"
          :menu="{
            testid: 'plugin-task-more', label: t('Task actions', '任务操作') + ' · ' + row.text,
            entries: [{
              id: 'delete-task', label: t('Delete task', '删除任务'), icon: 'trash',
              disabled: !transport || pending.has(row.id) ? t('Unavailable', '不可用') : undefined,
              run: event => activate(row.id, event, true),
            }],
          }"
        />
        <SidebarRowAction
          v-else-if="row.deleteActionId && sidebarList" data-testid="plugin-delete" :title="t('Delete task', '删除任务')"
          :aria-label="t('Delete task', '删除任务') + ' · ' + row.text"
          :disabled="!transport || pending.has(row.id)" @click.stop="activate(row.id, $event, true)"
        />
        <IconButton
          v-else-if="row.deleteActionId" type="button" icon="x" :size="16" :stroke="2"
          data-testid="plugin-delete" :title="t('Delete task', '删除任务')"
          :aria-label="t('Delete task', '删除任务') + ' · ' + row.text"
          class="pointer-events-none flex size-7 shrink-0 touch-manipulation items-center justify-center rounded-control text-muted opacity-0 group-hover/task:pointer-events-auto group-hover/task:opacity-100 group-focus-within/task:pointer-events-auto group-focus-within/task:opacity-100 max-md:size-11 max-md:pointer-events-auto max-md:opacity-100 enabled:hover:text-fg focus-visible:outline-2 focus-visible:outline-accent"
          :disabled="!transport || pending.has(row.id)" @click.stop="activate(row.id, $event, true)"
        />
      </div>
      <div v-else class="flex min-w-0 items-center gap-2 border-line py-1" :class="{ 'border-t': index > 0, 'mt-1 pt-2': actions[index - 1]?.checked !== undefined }">
        <span class="min-w-0 flex-1 text-fg [overflow-wrap:anywhere]" :class="sidebar && 'text-meta'" dir="auto">
          <PluginSpans :text="row.text" :spans="row.spans" />
        </span>
        <button
          type="button" data-testid="plugin-action"
          class="min-h-7 max-w-[45%] shrink-0 touch-manipulation rounded-control border border-line bg-surface px-2.5 py-1 text-xs font-medium text-accent [overflow-wrap:anywhere] transition-colors select-none hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-50 max-md:min-h-11 max-md:min-w-14 max-md:text-sm"
          :aria-label="row.label + ' · ' + row.text" :aria-busy="pending.has(row.id)"
          :disabled="!transport || pending.has(row.id)" @click.stop="activate(row.id, $event)"
        >{{ row.label }}</button>
      </div>
    </li>
  </ul>
</template>
