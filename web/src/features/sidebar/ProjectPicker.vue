<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { type ProjectRef } from '@/protocol/types'
import { inWorkspace } from '@/stores/daemons'
import { browsing, projectRef, workspace } from '@/stores/workspace'
import { baseName, displayPath } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { useHoldMenu } from './holdMenu'
import { ActionMenu, Icon, IconButton, Popover } from '@/ui'
import { chooseProject, openProjectForm, projectMenu, sidebar } from './actions'
import { keepHighlight, projectIndex } from './history'

// The sliders only switch grouping. The separate /project command uses the same anchor.
const groupBy = defineModel<'status' | 'project'>({ required: true })
const grouping = ref(false)
const open = computed(() => grouping.value || sidebar.pickerOpen)
const panel = ref<HTMLElement | null>(null)
const holdMenu = useHoldMenu()
const trigger = ref<HTMLElement | null>(null)
const list = ref<HTMLElement | null>(null)
const home = computed(() => browsing.value.info?.home)
const projects = computed(() => browsing.value.projects)
const needsSetup = computed(() => browsing.value.projectsLoaded && projects.value.length === 0)

const name = computed(() => workspace.project?.name || (workspace.cwd ? baseName(workspace.cwd) : t('No project', '无项目')))
const label = computed(() => t('Group sessions', '会话分组'))

function close() {
  grouping.value = false
  sidebar.pickerOpen = false
  trigger.value?.focus()
}

async function toggle() {
  if (open.value) return close()
  grouping.value = true
  await nextTick()
  panel.value?.querySelector<HTMLElement>('[aria-pressed="true"]')?.focus({ preventScroll: true })
}

function moveFocus(event: KeyboardEvent) {
  if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
  event.preventDefault()
  event.stopPropagation()
  // With two choices, both directions wrap to the other button.
  panel.value?.querySelector<HTMLElement>('button:not(:focus)')?.focus()
}

// ---- highlight, kept by identity when the list changes ----
const cursor = ref(0) // index; projects.length is the "Add project" row
const cursorRef = ref<ProjectRef | null>(null)
function setCursor(i: number) {
  cursor.value = i
  const p = projects.value[i]
  cursorRef.value = p ? projectRef(p) : null
}
watch(projects, (list) => {
  if (!sidebar.pickerOpen) return
  if (cursorRef.value) cursor.value = keepHighlight(list, cursorRef.value, cursor.value)
  else cursor.value = Math.min(cursor.value, list.length)
})

watch(
  () => sidebar.pickerOpen,
  async (open, _, cleanup) => {
    if (!open) return
    grouping.value = false
    document.addEventListener('mousedown', onDown, true)
    document.addEventListener('touchstart', onDown, true)
    cleanup(() => {
      document.removeEventListener('mousedown', onDown, true)
      document.removeEventListener('touchstart', onDown, true)
    })

    const i = projectIndex(projects.value, workspace.project)
    setCursor(i >= 0 ? i : 0)
    await nextTick()
    focusList()
  }, { immediate: true },
)

// Pinning leaves the list open but removes the focused, teleported menu item.
function focusList() {
  list.value?.focus({ preventScroll: true })
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing || e.target !== list.value) return
  const n = projects.value.length + 1
  if (e.key === 'ArrowDown') setCursor((cursor.value + 1) % Math.max(1, n))
  else if (e.key === 'ArrowUp') setCursor((cursor.value - 1 + Math.max(1, n)) % Math.max(1, n))
  else if (e.key === 'Enter') activate(cursor.value)
  else return
  e.preventDefault()
  list.value?.querySelector(`[data-index="${cursor.value}"]`)?.scrollIntoView({ block: 'nearest' })
}

function activate(i: number) {
  const p = projects.value[i]
  inWorkspace(() => p ? void chooseProject(p) : openProjectForm())
}

// Outside clicks close the list (but not clicks in a row's ⋯ menu).
function onDown(e: Event) {
  const n = e.target as Element
  if (trigger.value?.contains(n) || panel.value?.contains(n) || n.closest?.('[role="menu"],[role="dialog"]')) return
  sidebar.pickerOpen = false
}
</script>

<template>
  <IconButton v-if="needsSetup && groupBy === 'status'" icon="plus" :size="16" :label="t('Set up a project', '设置项目')"
    class="flex size-8 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg max-md:size-10"
    data-testid="project-setup" @click="inWorkspace(() => openProjectForm({ setup: true }))" />
  <!-- /project handles outside presses separately because nested menus teleport to body. -->
  <Popover :open="open" :escape="false" align="end" :width="grouping ? '10rem' : '18rem'" class="shrink-0"
    @update:open="grouping = $event">
    <template #trigger>
      <div v-if="!browsing.projectsLoaded && !workspace.cwd" class="size-8 rounded-control bg-line motion-safe:animate-pulse max-md:size-10" data-testid="project-skeleton" aria-hidden="true" />
      <button
        v-else ref="trigger" :aria-label="label" :title="label"
        class="flex size-8 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg max-md:size-10"
        :class="open && 'bg-hover'"
        :aria-expanded="open"
        :aria-controls="open ? 'mg-project-panel' : undefined"
        data-testid="project-button"
        :data-project="name" :data-cwd="workspace.cwd"
        @click="toggle"
      >
        <Icon name="sliders" :size="16" />
      </button>
    </template>
    <div id="mg-project-panel" ref="panel" class="py-1" @keydown.esc.stop.prevent="close">
      <div v-if="grouping" role="group" :aria-label="label" data-testid="group-menu" class="px-1" @keydown="moveFocus">
        <button
          v-for="mode in (['status', 'project'] as const)" :key="mode"
          class="flex min-h-9 w-full items-center justify-between gap-3 rounded-control px-3 text-ui hover:bg-hover focus-visible:bg-hover max-md:min-h-11 pointer-coarse:min-h-11"
          :aria-pressed="groupBy === mode" :data-testid="'group-' + mode"
          @click="groupBy = mode; close()"
        >
          {{ mode === 'status' ? t('By status', '按状态') : t('By project', '按项目') }}
          <Icon v-if="groupBy === mode" name="check" :size="16" class="text-accent" />
        </button>
      </div>
      <div
        v-else ref="list" tabindex="0" role="listbox" :aria-label="t('Projects', '项目')"
        class="max-h-[50vh] overflow-y-auto overscroll-contain outline-none"
        data-testid="project-list" @keydown="onKey"
      >
        <div
          v-for="(p, i) in projects"
          :key="p.name + '\u0000' + p.cwd"
          role="option"
          :data-index="i"
          :aria-selected="i === cursor"
          class="group relative mx-1 flex cursor-pointer items-center gap-2 rounded-control py-1.5 pl-4 pr-1.5 max-md:min-h-11 max-md:py-1"
          :class="i === cursor ? 'bg-hover' : ''"
          v-bind="narrow ? holdMenu : {}"
          data-testid="project-row"
          @mouseenter="setCursor(i)"
          @click="activate(i)"
        >
          <span class="absolute inset-y-0 left-0 flex w-4 items-center justify-center text-accent">
            <Icon v-if="p.name === workspace.project?.name && p.cwd === workspace.project?.cwd" name="check" :size="13" />
          </span>
          <span class="min-w-0 flex-1">
            <span class="flex items-center gap-1.5">
              <span class="truncate text-ui">{{ p.name }}</span>
              <span v-if="p.pinned" class="shrink-0 rounded bg-hover px-1 text-caption text-muted" data-testid="project-pinned">{{ t('pinned', '置顶') }}</span>
            </span>
            <span class="block truncate text-left font-mono text-caption text-dim [direction:rtl]" :title="p.cwd"><bdi>{{ displayPath(p.cwd, home) }}</bdi></span>
          </span>
          <ActionMenu class="max-md:absolute! max-md:right-1 max-md:[&>button]:flex max-md:[&>button]:h-10 max-md:[&>button]:w-10 max-md:[&>button]:items-center max-md:[&>button]:justify-center" :entries="projectMenu(p, focusList)" :label="t('Project actions', '项目操作')" testid="project-more" />
        </div>
        <div
          role="option"
          :data-index="projects.length"
          :aria-selected="cursor === projects.length"
          class="relative mx-1 mt-1 flex cursor-pointer items-center gap-2 rounded-control py-1.5 pl-4 pr-2 text-ui text-muted max-md:min-h-11"
          :class="cursor === projects.length ? 'bg-hover text-fg' : ''"
          data-testid="project-add"
          @mouseenter="setCursor(projects.length)"
          @click="activate(projects.length)"
        >
          <span class="absolute inset-y-0 left-0 flex w-4 items-center justify-center"><Icon name="plus" :size="13" /></span>
          {{ t('Add project…', '添加项目…') }}
        </div>
      </div>
    </div>
  </Popover>
</template>
