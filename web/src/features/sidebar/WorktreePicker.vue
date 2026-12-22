<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { baseName, displayPath, oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { connection } from '@/stores/connection'
import { activeTab, draftCheckouts, draftProject, isDraft, setDraftWorktree, type Tab } from '@/stores/sessions'
import { openLayer } from '@/stores/ui'
import { browsing, pinned, workspace } from '@/stores/workspace'
import { refreshWorktrees, worktrees } from '@/stores/worktrees'
import { Icon, Popover } from '@/ui'
import WorktreeCreate from './WorktreeCreate.vue'

const props = defineProps<{ tab: Tab }>()
const trigger = ref<HTMLButtonElement>()
const menu = ref<HTMLElement>()
const open = ref(false)
const project = computed(() => draftProject(props.tab))
const editable = computed(() => {
  const { tab } = props
  return activeTab.value === tab && isDraft(tab) && tab.phase === 'draft' && !tab.file &&
    !tab.creationId && !tab.receipt && !tab.sending && !tab.pending && !pinned.value &&
    workspace.cwd === project.value && connection.state === 'open'
})
const trees = computed(() => worktrees.value.worktrees)
const linked = computed(() => props.tab.cwd !== project.value)
const missing = computed(() => linked.value && !trees.value.some(tree => tree.cwd === props.tab.cwd))
const label = (cwd: string) => cwd === project.value ? t('Main workspace', '主工作区') : oneLine(baseName(cwd))
// The daemon may canonicalize the root; the draft still belongs to the original project path.
const drafts = computed(() => draftCheckouts(project.value).filter(cwd => cwd !== props.tab.cwd))
const choices = computed(() => {
  const listed = [{ ...trees.value[0], cwd: project.value }, ...trees.value.slice(1)]
  const missing = drafts.value.filter(cwd => !listed.some(tree => tree.cwd === cwd))
  return [...listed, ...missing.map(cwd => ({ cwd, branch: undefined }))]
})

watch([editable, () => connection.generation, project], () => { open.value = false })

function focusChoice() {
  const el = menu.value
  if (!open.value || !el || el.contains(document.activeElement)) return
  const item = el.querySelector<HTMLElement>('[aria-checked="true"]') ?? el.querySelector('button')
  item?.focus()
}

function show() {
  if (!editable.value || open.value) return
  open.value = true
  void nextTick(focusChoice)
  void refreshWorktrees().then(() => nextTick(focusChoice))
}

function close() {
  open.value = false
  trigger.value?.focus()
}

function navigate(e: KeyboardEvent) {
  const items = Array.from(menu.value!.querySelectorAll('button'))
  const i = items.indexOf(document.activeElement as HTMLButtonElement)
  if (e.key === 'ArrowDown') items[(i + 1) % items.length]?.focus()
  else if (e.key === 'ArrowUp') items[(i + items.length - 1) % items.length]?.focus()
  else if (e.key === 'Home') items[0]?.focus()
  else if (e.key === 'End') items.at(-1)?.focus()
  else if (e.key === 'Tab' || e.key === 'Escape') close()
  else return
  e.stopPropagation()
  if (e.key !== 'Tab') e.preventDefault()
}

function select(cwd: string) {
  if (editable.value && choices.value.some(choice => choice.cwd === cwd)) setDraftWorktree(props.tab, cwd)
  close()
}

function create() {
  close()
  if (!editable.value || !trees.value.length) return
  const { tab } = props
  const cwd = tab.cwd
  const root = project.value
  // The layer can outlive the active draft or even the connection that opened it.
  const generation = connection.generation
  openLayer(WorktreeCreate, {
    tab, project: root, trigger: trigger.value,
    current: () => editable.value && props.tab === tab && tab.cwd === cwd && project.value === root &&
      generation === connection.generation && !!trees.value.length,
  })
}
</script>

<template>
  <Popover v-if="editable && (trees.length || linked || drafts.length)" v-model:open="open" :escape="false"
    class="mt-2 w-[25rem] max-w-full" width="25rem" panel-class="p-1.5">
    <template #trigger>
      <button ref="trigger" data-testid="draft-worktree" aria-haspopup="menu" :aria-expanded="open"
        class="mx-auto flex max-w-full items-center gap-1.5 rounded-xl border px-3 py-1.5 text-sm max-md:min-h-10"
        :class="missing ? 'border-warning bg-warning-soft text-warning' : linked ? 'border-accent/30 bg-user text-accent' : 'border-line hover:bg-hover aria-expanded:bg-hover'"
        :title="oneLine(tab.cwd)" @click="open ? close() : show()" @keydown.down.prevent="show">
        <Icon name="branch" :size="16" class="shrink-0" />
        <span class="shrink-0" :class="!linked && 'text-muted'">{{ t('Worktree:', '工作树：') }}</span>
        <bdi class="truncate font-medium">{{ label(tab.cwd) }}</bdi>
        <span v-if="missing" class="shrink-0">({{ t('Missing', '未找到') }})</span>
        <span v-if="drafts.length" class="shrink-0 text-xs">{{ t('Saved drafts', '已存草稿') }} · {{ drafts.length }}</span>
        <Icon name="chevron-down" :size="14" class="shrink-0" />
      </button>
    </template>
    <div ref="menu" role="menu" data-testid="worktree-menu" :aria-label="t('Worktree', '工作树')" @keydown="navigate">
      <p v-if="missing" role="status" class="px-3 py-2 text-xs text-warning [overflow-wrap:anywhere]">
        {{ t('Selected worktree not found:', '未找到选中的工作树：') }} <bdi>{{ oneLine(tab.cwd) }}</bdi>
      </p>
      <button v-for="tree in choices" :key="tree.cwd" role="menuitemradio" :aria-checked="tree.cwd === tab.cwd"
        class="flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left hover:bg-hover focus-visible:bg-hover aria-checked:bg-selected"
        data-testid="worktree-option" @click="select(tree.cwd)">
        <span class="min-w-0 flex-1">
          <span class="flex items-center gap-2">
            <bdi class="truncate text-sm font-medium">{{ label(tree.cwd) }}</bdi>
            <span v-if="drafts.includes(tree.cwd)" class="shrink-0 text-xs text-accent">{{ t('Saved draft', '已存草稿') }}</span>
            <span v-if="tree.cwd !== project && !trees.some(t => t.cwd === tree.cwd)" class="text-xs text-warning">{{ t('Missing', '未找到') }}</span>
            <code v-else-if="trees.length" :title="oneLine(tree.branch)" class="flex min-w-0 items-center gap-1 text-xs text-muted">
              <Icon name="branch" :size="13" class="shrink-0" />
              <bdi class="truncate">{{ oneLine(tree.branch) || t('Detached HEAD', '分离的 HEAD') }}</bdi>
            </code>
          </span>
          <span class="block truncate font-mono text-xs text-muted [direction:rtl]" :title="oneLine(tree.cwd)">
            <bdi>{{ oneLine(displayPath(tree.cwd, browsing.info?.home)) }}</bdi>
          </span>
        </span>
        <Icon v-if="tab.cwd === tree.cwd" name="check" :size="16" class="shrink-0 text-accent" />
      </button>
      <template v-if="trees.length">
        <div role="separator" class="my-1 border-t border-line" />
        <button role="menuitem" aria-haspopup="dialog" data-testid="worktree-new" @click="create"
          class="flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-sm text-accent hover:bg-hover focus-visible:bg-hover">
          <Icon name="plus" :size="16" />{{ t('New worktree', '新建工作树') }}
        </button>
      </template>
    </div>
  </Popover>
</template>
