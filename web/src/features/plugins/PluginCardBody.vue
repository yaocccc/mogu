<script setup lang="ts">
import { pluginSidebarOf } from '@/stores/daemon'
import { computed, nextTick, onBeforeUnmount, reactive, watch } from 'vue'
import { oneLine, plainLines } from '@/lib/format'
import { t } from '@/lib/i18n'
import { isUnknownOutcome } from '@/protocol/errors'
import { Methods, type DisplayAction, type PluginCard } from '@/protocol/types'
import { call, connection } from '@/stores/connection'

import { dash } from '@/stores/dashboard'
import { bindingKey } from '@/stores/routes'
import { activeTab, isDraft, newDraft, onHome, onInbox, sessions, setDraft } from '@/stores/sessions'
import { toast, ui } from '@/stores/ui'
import { browsing, pinned, workspace } from '@/stores/workspace'
import { attachmentsOf } from '../composer/state'
import { cardContent, type DisplayControls } from './cards'
import DisplayBlocks from './DisplayBlocks.vue'
import { viewRequest } from './views'
import PluginSpans from './PluginSpans.vue'
import { sidebarLines, styledSpans } from './spans'

const props = defineProps<{ card: PluginCard; sidebar?: boolean }>()
const pending = reactive(new Set<string>())
const owner = computed(() => props.sidebar ? pinned.value : null)
const transport = computed(() => owner.value ? owner.value.call : connection.state === 'open' ? call : undefined)
const content = computed(() => cardContent(props.card))
// Bind each control to the rendered snapshot, not the ID a reactive object
// might hold by the time a queued click reaches it.
const controls = computed<DisplayControls | undefined>(() => {
  const snapshot = content.value
  if (!snapshot) return
  const host = owner.value
  const generation = connection.generation
  const send = transport.value
  return {
    sidebar: props.sidebar, disabled: !send, pending,
    activate(action, event) {
      if (snapshot !== content.value || host !== owner.value || generation !== connection.generation || send !== transport.value) return
      void activate(action, event)
    },
  }
})
const text = computed(() => plainLines(props.card.text))
const spans = computed(() => styledSpans(text.value, props.card.spans))

// Buttons rotate with their action IDs, but the keyed list item survives.
// Restore keyboard focus to that item (or its neighbour after deletion).
let restoreFocus: (() => boolean) | undefined
watch([content, () => pending.size], () => {
  if (restoreFocus?.()) restoreFocus = undefined
}, { flush: 'post' })

let disposed = false
onBeforeUnmount(() => { disposed = true })

async function activate(action: DisplayAction, event: MouseEvent) {
  restoreFocus = undefined
  const actionId = action.id
  const send = transport.value
  const published = props.sidebar ? pluginSidebarOf(browsing.value.info) : dash.data?.pluginCards
  // The store may already have advanced before Vue patches this card.
  if (disposed || !send || pending.has(actionId) || !published?.includes(props.card) ||
      content.value?.actions.get(actionId) !== action) return
  const host = owner.value
  const generation = connection.generation
  const current = () => owner.value === host && (host ? host.call === send : connection.generation === generation)
  const tab = activeTab.value
  const key = bindingKey(tab)
  const home = onHome.value
  const cwd = home ? workspace.cwd : tab?.cwd
  const project = workspace.project
  const url = connection.url
  const logical = tab?.logicalId
  const draft = home ? sessions.tabs.find(t => isDraft(t) && !t.isolated) : tab
  // Keep the draft untouched while the action runs. A reply cannot insert
  // into a different host or replace typing, even after the text was erased.
  let edited = !!draft?.draft || !!attachmentsOf(draft?.id).length
  const stop = watch([() => draft?.draft, () => attachmentsOf(draft?.id).length],
    () => { edited = true }, { flush: 'sync', once: true })
  const button = event.currentTarget
  if (event.detail === 0 && button instanceof HTMLElement && button === document.activeElement) {
    const item = button.closest('li')
    const next = item?.nextElementSibling ?? item?.previousElementSibling
    const until = Date.now() + 5000
    restoreFocus = () => {
      const focused = document.activeElement
      if (Date.now() > until || !current() || tab !== activeTab.value ||
          (focused !== document.body && focused !== button)) return true
      if (button.isConnected) {
        if (!pending.has(actionId)) button.focus()
        return false
      }
      const target = item?.isConnected ? item : next
      if (target?.isConnected) target.querySelector<HTMLElement>('[role="checkbox"]:not([disabled])')?.focus()
      return true
    }
  }
  const trigger = button instanceof HTMLElement ? button : document.activeElement
  const valid = () => current() && !onInbox.value && transport.value === send && (home
    ? connection.url === url && !pinned.value && workspace.cwd === cwd && workspace.project === project
    : tab?.cwd === cwd)
  let request = viewRequest(valid, trigger)
  pending.add(actionId)
  try {
    const result = await send(Methods.PluginsAct, { cardId: props.card.id, actionId })
    if (!current()) return
    const editor = plainLines(result.editor)
    let target = tab
    if (editor) {
      // The one-shot view guard also remembers temporary navigation away from Home.
      if (home && request.active() && !edited && !draft?.pending && !draft?.sending && !draft?.receipt) {
        request.stop()
        target = newDraft(cwd)
        // Bind any accompanying view to the draft we just opened, not Home.
        request = viewRequest(valid, trigger)
      }
      if (host || onInbox.value || !target || target !== activeTab.value || target.cwd !== cwd || edited ||
          (home ? !isDraft(target) : bindingKey(target) !== key || target.logicalId !== logical) ||
          target.draft || attachmentsOf(target.id).length) {
        toast('warning', t('Plugin result not inserted. Check the draft and session.', '未填入插件结果，请检查草稿和当前会话。'))
        target = null
      } else setDraft(target.id, editor)
    }
    if (request.present(result)) restoreFocus = undefined
    else if (editor && target) void nextTick(() => {
      if (!onInbox.value && activeTab.value === target && !ui.layers.length) ui.inputFocus++
    })
    const message = oneLine(result.notify)
    if (message) toast('info', message)
  } catch (e) {
    if (current()) toast('warning', isUnknownOutcome(e)
      ? t('Plugin action outcome unknown. No retry.', '插件操作结果未知，未重试。')
      : t('Plugin action failed or expired. No retry.', '插件操作失败或已失效，未重试。'))
  } finally {
    request.stop()
    stop()
    pending.delete(actionId)
  }
}
</script>

<template>
  <DisplayBlocks
    v-if="content" :blocks="content.blocks" :controls="controls"
    :class="sidebar && ['text-meta', !content.progress && 'pl-3 pr-2.5']"
  />
  <template v-else>
    <slot v-if="!spans">{{ text }}</slot>
    <p v-else-if="sidebar" class="pl-3 pr-2.5 text-meta text-muted" data-testid="plugin-sidebar-text">
      <span v-for="(line, i) in sidebarLines(spans)" :key="i" class="block truncate whitespace-pre" :title="line.text">
        <PluginSpans :text="line.text || '\u00a0'" :spans="line.spans" />
      </span>
    </p>
    <p v-else class="whitespace-pre-wrap [overflow-wrap:anywhere]"><PluginSpans :text="text" :spans="spans" /></p>
  </template>
</template>
