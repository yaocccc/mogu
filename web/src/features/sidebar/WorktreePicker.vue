<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Codes, Methods, type FSGitWorktreesResult, type GitWorktree } from '@/protocol/types'
import { errorCode } from '@/protocol/errors'
import { draftProjectCwd, setDraftWorktree, type Tab } from '@/stores/sessions'
import { call, connection } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { displayBaseRef, invalidBranchName, unavailableLabel, worktreeLabel } from '@/stores/worktrees'
import { ui } from '@/stores/ui'
import { displayPath, trimDir } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Button, Icon, Modal, Spinner } from '@/ui'

const props = defineProps<{ tab: Tab; trigger: HTMLElement }>()
const emit = defineEmits<{ close: [] }>()

const projectCwd = computed(() => draftProjectCwd(props.tab))
const home = computed(() => daemon.info?.home)

// Each opening reads its own snapshot; nothing else changes it underneath.
const info = ref<FSGitWorktreesResult | null>(null)
const failed = ref(false)
let seq = 0
watch(
  () => [projectCwd.value, connection.state, connection.generation] as const,
  async ([cwd, state]) => {
    const mine = ++seq
    info.value = null
    failed.value = false
    if (!cwd || state !== 'open') return
    try {
      const res = await call(Methods.FSGitWorktrees, { cwd })
      if (mine === seq) info.value = res
    } catch (e) {
      if (mine !== seq) return
      if (errorCode(e) === Codes.UnknownMethod) info.value = { isGit: false }
      else failed.value = true
    }
  },
  { immediate: true },
)

const current = computed(() => info.value?.worktrees?.find(w => w.current))
const others = computed(() => info.value?.worktrees?.filter(w => !w.current) ?? [])
const localRefs = computed(() => info.value?.refs?.filter(r => r.kind === 'local') ?? [])
const remoteRefs = computed(() => info.value?.refs?.filter(r => r.kind === 'remote') ?? [])

const isDefaultSelected = computed(() => !props.tab.worktree)
const isSelected = (wt: GitWorktree) => props.tab.worktree?.mode === 'existing' && !!wt.cwd && trimDir(props.tab.worktree.path) === trimDir(wt.cwd)
const liveCount = (wt: GitWorktree) => wt.cwd ? daemon.live.filter(s => !s.hidden && trimDir(s.cwd) === trimDir(wt.cwd!)).length : 0

function finish() {
  emit('close')
  ui.inputFocus++
}

function cancel() {
  emit('close')
  props.trigger.focus()
}

function selectDefault() {
  setDraftWorktree(props.tab, undefined)
  finish()
}

function selectExisting(wt: GitWorktree) {
  if (!wt.cwd || wt.unavailable) return
  setDraftWorktree(props.tab, { mode: 'existing', path: wt.cwd })
  finish()
}

// ---- create form: one branch name; an existing free branch is checked out ----
const creating = ref(false)
const branch = ref('')
const base = ref('')
const error = ref('')
const existing = computed(() => localRefs.value.find(r => r.name === branch.value.trim()))
const hint = computed(() => {
  if (existing.value?.checkedOutAt) return ''
  if (existing.value) return t('Will check out the existing branch.', '将检出已有分支。')
  return t('Will create a new branch from the base.', '将以基准分支为起点新建分支。')
})

function openCreateForm() {
  const cur = props.tab.worktree?.mode === 'create' ? props.tab.worktree : undefined
  branch.value = cur?.branch ?? ''
  base.value = cur?.base || info.value?.defaultBase || 'HEAD'
  error.value = ''
  creating.value = true
}

function confirmCreate() {
  const name = branch.value.trim()
  if (invalidBranchName(name)) {
    error.value = t('Invalid Git branch name.', '无效的 Git 分支名。')
    return
  }
  if (existing.value?.checkedOutAt) {
    error.value = t('This branch is already checked out in another worktree; select it from the list.', '该分支已在其他 Worktree 中检出，请直接在列表中选择。')
    return
  }
  setDraftWorktree(props.tab, { mode: 'create', ...(name ? { branch: name } : {}), ...(existing.value ? {} : { base: base.value || 'HEAD' }) })
  finish()
}

function navigate(event: KeyboardEvent) {
  if (creating.value || !['Tab', 'ArrowUp', 'ArrowDown'].includes(event.key)) return
  const buttons = Array.from((event.currentTarget as HTMLElement).querySelectorAll<HTMLButtonElement>('button:not(:disabled)'))
  if (!buttons.length) return
  const index = buttons.indexOf(event.target as HTMLButtonElement)
  const back = event.key === 'ArrowUp' || (event.key === 'Tab' && event.shiftKey)
  event.preventDefault()
  buttons[(index + (back ? -1 : 1) + buttons.length) % buttons.length]?.focus()
}
</script>

<template>
  <Modal
    class="worktree-picker"
    :title="creating ? t('New worktree', '新建 Worktree') : t('Choose worktree', '选择 Worktree')"
    :width="creating ? '32rem' : '30rem'"
    @close="cancel"
    @keydown="navigate"
  >
    <form v-if="creating" class="space-y-4" data-testid="worktree-create-form" @submit.prevent="confirmCreate">
      <div class="space-y-1.5">
        <label class="block text-xs font-medium text-muted" for="mg-wt-branch">{{ t('Branch (new or existing, optional)', '分支名（新建或已有，可选）') }}</label>
        <input
          id="mg-wt-branch"
          v-model="branch"
          autofocus
          spellcheck="false"
          autocomplete="off"
          list="mg-wt-branches"
          :placeholder="t('Leave blank to auto-generate (e.g. mogu/20261222-a3f1)', '留空自动生成（如 mogu/20261222-a3f1）')"
          class="w-full rounded-lg border border-line bg-surface px-3 py-2 font-mono text-[13px] outline-none focus:border-accent"
          data-testid="worktree-branch"
          @input="error = ''"
        />
        <datalist id="mg-wt-branches">
          <option v-for="r in localRefs.filter(r => !r.checkedOutAt)" :key="r.ref" :value="r.name" />
        </datalist>
        <p v-if="hint" class="text-[11px] text-dim" data-testid="worktree-hint">{{ hint }}</p>
      </div>
      <div v-if="!existing" class="space-y-1.5">
        <label class="block text-xs font-medium text-muted" for="mg-wt-base">{{ t('Base branch', '基准分支') }}</label>
        <select
          id="mg-wt-base"
          v-model="base"
          class="w-full rounded-lg border border-line bg-surface px-3 py-2 font-mono text-[13px] outline-none focus:border-accent"
          data-testid="worktree-base"
        >
          <option v-if="info?.defaultBase === 'HEAD' || !info?.refs?.length" value="HEAD">HEAD</option>
          <optgroup v-if="localRefs.length" :label="t('Local branches', '本地分支')">
            <option v-for="r in localRefs" :key="r.ref" :value="r.ref">{{ r.name }}{{ r.current ? t(' (current)', '（当前）') : '' }}</option>
          </optgroup>
          <optgroup v-if="remoteRefs.length" :label="t('Remote branches', '远程分支')">
            <option v-for="r in remoteRefs" :key="r.ref" :value="r.ref">{{ r.name }}</option>
          </optgroup>
        </select>
      </div>
      <p class="text-[11px] text-dim">{{ t('Created when you send the first message. Deleting the session keeps the worktree.', '将在发送首条消息时创建；删除会话不会删除该 Worktree。') }}</p>
      <p v-if="error" class="text-xs text-danger" role="alert" data-testid="worktree-error">{{ error }}</p>
      <button type="submit" class="hidden" />
    </form>

    <div v-else class="space-y-1" data-testid="worktree-list">
      <div v-if="!info && !failed" class="flex items-center gap-2 px-3 py-4 text-sm text-muted" data-testid="worktree-loading">
        <Spinner />{{ t('Loading worktrees…', '正在加载 Worktree…') }}
      </div>
      <div v-else-if="!info?.isGit" class="px-3 py-4 text-sm text-muted" data-testid="worktree-unavailable">
        {{ failed ? t('Could not load worktrees', '无法加载 Worktree 列表') : t('Not a Git repository', '当前目录不是 Git 仓库') }}
      </div>
      <template v-else>
        <div
          v-if="tab.worktree?.mode === 'create'"
          class="mb-2 flex items-center gap-2 rounded-control border border-dashed border-accent/60 bg-accent-soft/50 px-3 py-2 text-left"
          data-testid="worktree-pending-row"
        >
          <Icon name="branch" :size="15" class="shrink-0 text-accent" />
          <div class="min-w-0 flex-1">
            <p class="truncate text-sm font-medium text-fg">
              {{ tab.worktree.branch || t('Auto branch', '自动生成分支') }}
              <span v-if="tab.worktree.base" class="font-normal text-muted"> ← {{ displayBaseRef(tab.worktree.base) }}</span>
            </p>
            <p class="text-xs text-muted">{{ t('Will be created on first send', '发送首条消息时创建') }}</p>
          </div>
          <button type="button" class="rounded-control px-2 py-1 text-xs text-accent hover:bg-hover" data-testid="worktree-edit-pending" @click="openCreateForm">
            {{ t('Edit', '编辑') }}
          </button>
        </div>

        <button
          type="button"
          class="flex w-full items-center gap-3 rounded-control px-3 py-2 text-left hover:bg-hover aria-[current=true]:bg-selected"
          :aria-current="isDefaultSelected || undefined"
          data-testid="worktree-default"
          @click="selectDefault"
        >
          <Icon name="folder" :size="16" class="shrink-0 text-muted" />
          <span class="min-w-0 flex-1">
            <span class="flex items-center gap-1.5">
              <span class="truncate text-sm font-medium">{{ t('Current directory', '当前目录') }}</span>
              <span v-if="current?.branch" class="shrink-0 rounded bg-hover px-1.5 font-mono text-[11px] text-muted">{{ current.branch }}</span>
            </span>
            <span class="block truncate text-left font-mono text-xs text-muted [direction:rtl]" :title="projectCwd">
              <bdi>{{ displayPath(projectCwd, home) }}</bdi>
            </span>
          </span>
          <Icon v-if="isDefaultSelected" name="check" :size="16" class="shrink-0 text-accent" />
        </button>

        <button
          v-for="wt in others"
          :key="wt.path"
          type="button"
          :disabled="!wt.cwd || !!wt.unavailable"
          class="flex w-full items-center gap-3 rounded-control px-3 py-2 text-left hover:bg-hover disabled:cursor-not-allowed disabled:opacity-50 aria-[current=true]:bg-selected"
          :aria-current="isSelected(wt) || undefined"
          data-testid="worktree-row"
          @click="selectExisting(wt)"
        >
          <Icon name="branch" :size="16" class="shrink-0 text-muted" />
          <span class="min-w-0 flex-1">
            <span class="flex items-center gap-1.5">
              <bdi class="truncate font-mono text-sm font-medium">{{ worktreeLabel(wt) }}</bdi>
              <span v-if="wt.unavailable" class="shrink-0 rounded bg-danger/15 px-1.5 text-[11px] text-danger">{{ unavailableLabel(wt.unavailable) }}</span>
              <span v-else-if="wt.locked" class="shrink-0 rounded bg-hover px-1.5 text-[11px] text-muted">{{ t('locked', '已锁定') }}</span>
              <span v-else-if="liveCount(wt) > 0" class="shrink-0 rounded bg-accent-soft px-1.5 text-[11px] text-accent">{{ liveCount(wt) }} {{ t('active', '活跃') }}</span>
            </span>
            <span class="block truncate text-left font-mono text-xs text-muted [direction:rtl]" :title="wt.cwd || wt.path">
              <bdi>{{ displayPath(wt.cwd || wt.path, home) }}</bdi>
            </span>
          </span>
          <Icon v-if="isSelected(wt)" name="check" :size="16" class="shrink-0 text-accent" />
        </button>

        <button
          type="button"
          :disabled="info.canCreate === false"
          class="flex w-full items-center gap-3 rounded-control px-3 py-2.5 text-left text-sm text-muted hover:bg-hover hover:text-fg disabled:cursor-not-allowed disabled:opacity-50"
          data-testid="worktree-new"
          @click="openCreateForm"
        >
          <Icon name="plus" :size="16" class="shrink-0" />
          <span class="min-w-0 flex-1">
            <span class="block">{{ t('New worktree (created on send)…', '新建 Worktree（发送时创建）…') }}</span>
            <span v-if="info.canCreate === false" class="block text-xs text-dim">{{ t('Repository has no commits yet', '仓库尚无提交，无法创建') }}</span>
          </span>
        </button>
      </template>
    </div>

    <template v-if="creating" #footer>
      <Button variant="ghost" @click="creating = false">{{ t('Back', '返回') }}</Button>
      <Button variant="primary" data-testid="worktree-confirm" @click="confirmCreate">{{ t('Use worktree', '确认使用') }}</Button>
    </template>
  </Modal>
</template>

<style scoped>
.worktree-picker { align-items: center; padding: 1rem; }
.worktree-picker :deep([role="dialog"]) { border-radius: 1rem; }
</style>
