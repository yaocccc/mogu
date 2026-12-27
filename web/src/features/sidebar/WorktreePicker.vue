<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { baseName, oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { phoneKeyboard } from '@/lib/media'
import { connection } from '@/stores/connection'
import { disambiguateLabels } from '@/stores/routes'
import { activeTab, draftProject, isDraft, setDraftWorktree, type Tab } from '@/stores/sessions'
import { pinned, workspace } from '@/stores/workspace'
import { refreshWorktrees, worktrees } from '@/stores/worktrees'
import { Icon, Popover } from '@/ui'
import WorktreeCreate from './WorktreeCreate.vue'

const props = defineProps<{ tab: Tab }>()
const trigger = ref<HTMLButtonElement>()
const menu = ref<HTMLElement>()
const creator = ref<InstanceType<typeof WorktreeCreate>>()
const busy = computed(() => creator.value?.busy)
const open = ref(false)
const query = ref('')
const project = computed(() => draftProject(props.tab))
const editable = computed(() => {
  const { tab } = props
  return activeTab.value === tab && isDraft(tab) && tab.phase === 'draft' && !tab.file &&
    !tab.isolated && !tab.receipt && !tab.sending && !tab.pending && !pinned.value &&
    workspace.cwd === project.value && connection.state === 'open'
})
const trees = computed(() => worktrees.value.worktrees)
const linked = computed(() => props.tab.cwd !== project.value)
const missing = computed(() => linked.value && !trees.value.some(tree => tree.cwd === props.tab.cwd))
const treeName = (cwd: string) => cwd === project.value ? t('Main workspace', '主工作区') : oneLine(baseName(cwd))
// The daemon may canonicalize the root; the draft still belongs to the original project path.
const choices = computed(() => [project.value, ...trees.value.slice(1).map(tree => tree.cwd)]
  .map(cwd => ({ cwd, name: treeName(cwd) })))
const labels = computed(() => disambiguateLabels(choices.value.map(c => [c.cwd, c.name])))
const label = (cwd: string) => labels.value.get(cwd) ?? treeName(cwd)
const matches = computed(() => {
  const filter = query.value.trim().toLowerCase()
  if (!filter || !trees.value.length) return choices.value
  return choices.value.filter(choice => choice.name.toLowerCase().includes(filter))
})
const exactMatches = computed(() => matches.value.filter(choice => choice.name === query.value.trim()))

watch(editable, () => { open.value = false })
watch([project, () => workspace.cwd, pinned, () => connection.generation, () => connection.state], () => {
  open.value = false
  if (editable.value) void refreshWorktrees()
}, { immediate: true })

function show() {
  if (!editable.value || open.value) return
  query.value = ''
  open.value = true
  void refreshWorktrees()
  void nextTick(() => {
    const el = menu.value
    if (!el) return
    const selected = el.querySelector<HTMLElement>('[aria-checked="true"]')
    selected?.scrollIntoView?.({ block: 'nearest' })
    const input = phoneKeyboard.value ? null : el.querySelector('input')
    const target = input ?? selected ?? el.querySelector<HTMLElement>('[role="menuitemradio"]')
    target?.focus()
  })
}

function close() {
  open.value = false
  void nextTick(() => trigger.value?.focus())
}

function navigate(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229 || busy.value) return
  const el = menu.value!
  const input = el.querySelector('input')
  const firstButton = el.querySelector<HTMLButtonElement>('button:not([disabled])')
  const items = Array.from(el.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]'))
  const i = items.indexOf(e.target as HTMLButtonElement)
  if (e.key === 'Escape') close()
  else if (e.key === 'Tab') {
    if (!e.shiftKey && e.target === input && firstButton) return
    if (e.shiftKey && input && e.target !== input) input.focus()
    else {
      open.value = false
      trigger.value?.focus()
      return
    }
  } else if (e.key === 'ArrowDown') (items[i + 1] ?? items[0])?.focus()
  else if (e.key === 'ArrowUp') (items[i - 1] ?? items.at(-1))?.focus()
  else if (i >= 0 && e.key === 'Home') items[0]?.focus()
  else if (i >= 0 && e.key === 'End') items.at(-1)?.focus()
  else if (e.key === 'Enter' && e.target === input) {
    const candidates = matches.value.length === 1 ? matches.value : exactMatches.value
    if (candidates.length === 1) select(candidates[0].cwd)
    else (items[0] ?? firstButton)?.focus() // Let the user confirm an ambiguous match or creation.
  } else return
  e.stopPropagation()
  e.preventDefault()
}

function select(cwd: string) {
  if (busy.value) return
  if (editable.value && cwd !== props.tab.cwd && choices.value.some(choice => choice.cwd === cwd)) {
    setDraftWorktree(props.tab, cwd)
  }
  close()
}
</script>

<template>
  <Popover v-if="editable && (trees.length || linked)" :open="open" :escape="false" @update:open="!busy && (open = $event)"
    class="mt-1 w-[25rem] max-w-full" width="25rem" panel-class="p-1.5">
    <template #trigger>
      <button ref="trigger" data-testid="draft-worktree" aria-haspopup="menu" :aria-expanded="open" :disabled="busy"
        class="relative mx-auto flex max-w-full items-center gap-2 rounded-full border px-3 py-1 text-meta leading-4 max-md:before:absolute max-md:before:-inset-y-2 max-md:before:inset-x-0"
        :class="missing ? 'border-warning bg-warning-soft text-warning'
          : linked ? 'border-accent/30 bg-accent/5 text-accent hover:bg-accent/10 aria-expanded:bg-accent/10'
          : 'border-line bg-surface/80 text-muted hover:bg-hover aria-expanded:bg-hover'"
        :title="label(tab.cwd)" @click="open ? close() : show()" @keydown.down.prevent="show">
        <Icon name="branch" :size="13" class="shrink-0" />
        <bdi class="truncate">{{ label(tab.cwd) }}</bdi>
        <Icon name="chevron-down" :size="12" class="shrink-0 opacity-75" />
      </button>
    </template>
    <div ref="menu" data-testid="worktree-menu" @keydown="navigate">
      <WorktreeCreate v-if="trees.length" ref="creator" v-model="query" :tab="tab"
        :exists="exactMatches.length > 0" @created="close" />
      <p v-if="missing" role="status" class="px-3 py-2 text-xs text-warning">
        {{ t('The selected worktree is missing.', '未找到选中的工作树') }}
      </p>
      <div v-if="matches.length" role="menu" :aria-label="t('Worktree', '工作树')"
        class="max-h-[min(16rem,calc(var(--mg-viewport-height)*0.4))] overflow-y-auto overscroll-contain"
        :class="trees.length > 0 && 'mt-1 border-t border-line pt-1'">
        <button v-for="choice in matches" :key="choice.cwd" role="menuitemradio" :aria-checked="choice.cwd === tab.cwd"
          class="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-left text-sm hover:bg-hover focus-visible:bg-hover aria-checked:bg-selected max-md:min-h-11"
          data-testid="worktree-option" :disabled="busy" :title="label(choice.cwd)" @click="select(choice.cwd)">
          <Icon name="branch" :size="15" class="shrink-0 text-muted" />
          <bdi class="truncate">{{ label(choice.cwd) }}</bdi>
          <Icon v-if="tab.cwd === choice.cwd" name="check" :size="16" class="ml-auto shrink-0 text-accent" />
        </button>
      </div>
    </div>
  </Popover>
</template>
