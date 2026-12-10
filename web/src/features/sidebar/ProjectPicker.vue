<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { Methods } from '@/protocol/types'
import type { Project, ProjectRef } from '@/protocol/types'
import { call } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { setCwd, workspace } from '@/stores/workspace'
import { ui } from '@/stores/ui'
import { narrow } from '@/lib/media'
import { baseName, displayPath } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import RowMenu from './RowMenu.vue'
import { askDeleteProject, chooseProject, openProjectForm, pinProject, sidebar } from './actions'
import { keepHighlight, projectIndex, type MenuEntry } from './history'

/**
 * The project header and its inline list (pi-goui/TUI style: the list opens
 * under the header, inside the sidebar). Which project is selected is this
 * page's own state; choosing one also marks it most recently used.
 */
const root = ref<HTMLElement | null>(null)
const list = ref<HTMLElement | null>(null)
const home = computed(() => daemon.info?.home)
const projects = computed(() => daemon.projects)
const supported = computed(() => daemon.projectsSupported)
const needsSetup = computed(() => supported.value && daemon.projectsLoaded && projects.value.length === 0)

const name = computed(() => workspace.project?.name || (workspace.cwd ? baseName(workspace.cwd) : t('No project', '无项目')))
const path = computed(() => displayPath(workspace.cwd, home.value))

// ---- highlight, kept by identity when the list changes ----
const cursor = ref(0) // index; projects.length is the "Add project" row
const cursorRef = ref<ProjectRef | null>(null)
function setCursor(i: number) {
  cursor.value = i
  const p = projects.value[i]
  cursorRef.value = p ? { name: p.name, cwd: p.cwd } : null
}
watch(projects, (list) => {
  if (!sidebar.pickerOpen) return
  if (cursorRef.value) cursor.value = keepHighlight(list, cursorRef.value, cursor.value)
  else cursor.value = Math.min(cursor.value, list.length)
})

watch(
  () => sidebar.pickerOpen,
  async (open) => {
    if (!open) return
    if (!supported.value) void loadDirs()
    const i = projectIndex(projects.value, workspace.project)
    setCursor(i >= 0 ? i : 0)
    await nextTick()
    list.value?.focus({ preventScroll: true })
  },
)

function toggle() {
  if (needsSetup.value) return openProjectForm({ setup: true })
  sidebar.pickerOpen = !sidebar.pickerOpen
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing) return
  const n = supported.value ? projects.value.length + 1 : dirs.value.length
  if (e.key === 'ArrowDown') setCursor((cursor.value + 1) % Math.max(1, n))
  else if (e.key === 'ArrowUp') setCursor((cursor.value - 1 + Math.max(1, n)) % Math.max(1, n))
  else if (e.key === 'Enter') activate(cursor.value)
  else if (e.key === 'Escape') {
    sidebar.pickerOpen = false
    e.stopPropagation()
  } else return
  e.preventDefault()
  list.value?.querySelector(`[data-index="${cursor.value}"]`)?.scrollIntoView({ block: 'nearest' })
}

function activate(i: number) {
  if (!supported.value) {
    const d = dirs.value[i]
    if (d) pickDir(d)
    return
  }
  const p = projects.value[i]
  if (p) void chooseProject(p)
  else openProjectForm()
}

function menu(p: Project): MenuEntry[] {
  return [
    { id: 'pin', label: p.pinned ? t('Unpin', '取消置顶') : t('Pin to top', '置顶'), icon: 'pin', run: () => void pinProject(p) },
    { id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => openProjectForm({ rename: p }) },
    { id: 'delete', label: t('Remove from list…', '从列表移除…'), icon: 'trash', run: () => askDeleteProject(p) },
  ]
}

// Outside clicks close the list (but not clicks in a row's ⋯ menu).
function onDown(e: Event) {
  const n = e.target as Element
  if (root.value?.contains(n) || n.closest?.('[role="menu"],[role="dialog"]')) return
  sidebar.pickerOpen = false
}
watch(
  () => sidebar.pickerOpen,
  (open) => {
    if (open) document.addEventListener('mousedown', onDown, true)
    else document.removeEventListener('mousedown', onDown, true)
  },
)
onBeforeUnmount(() => document.removeEventListener('mousedown', onDown, true))

// ---- older daemons: recent directories instead of projects ----
const dirs = ref<string[]>([])
async function loadDirs() {
  try {
    const v = await call(Methods.SessionsDirs, { limit: 20 })
    const all = [daemon.info?.defaultCwd ?? '', ...(v.dirs ?? [])].filter(Boolean)
    dirs.value = [...new Set(all)]
  } catch {
    dirs.value = daemon.info?.defaultCwd ? [daemon.info.defaultCwd] : []
  }
}
function pickDir(d: string) {
  setCwd(d)
  sidebar.pickerOpen = false
  if (narrow.value) ui.drawerOpen = false
}
</script>

<template>
  <!-- The list floats over the sidebar below the header: opening it never
       pushes the sessions down. -->
  <div ref="root" class="relative">
    <div class="flex h-12 items-center border-b border-line px-2">
      <button
        v-if="needsSetup"
        class="relative flex w-full items-center gap-2 rounded-control border border-dashed border-line py-1 pl-5 pr-2 text-left hover:bg-hover"
        data-testid="project-setup"
        @click="openProjectForm({ setup: true })"
      >
        <!-- In the left gutter, on the name's own line (py-1, leading-5), like the + of New session below. -->
        <span class="absolute left-0 top-1 flex h-5 w-5 items-center justify-center text-muted" aria-hidden="true"><Icon name="layers" :size="14" /></span>
        <span class="min-w-0 flex-1">
          <span class="block text-ui font-semibold leading-5">{{ t('Set up a project', '设置项目') }}</span>
          <span class="block truncate text-left font-mono text-caption leading-4 text-dim [direction:rtl]"><bdi>{{ path }}</bdi></span>
        </span>
        <Icon name="plus" :size="14" class="shrink-0 text-dim" />
      </button>
      <button
        v-else
        class="relative flex w-full items-center gap-2 rounded-control py-1 pl-5 pr-2 text-left hover:bg-hover"
        :class="sidebar.pickerOpen && 'bg-hover'"
        :aria-expanded="sidebar.pickerOpen"
        aria-controls="mg-project-list"
        data-testid="project-button"
        @click="toggle"
      >
        <!-- In the left gutter, on the name's own line (py-1, leading-5), like the + of New session below. -->
        <span class="absolute left-0 top-1 flex h-5 w-5 items-center justify-center text-muted" aria-hidden="true"><Icon name="layers" :size="14" /></span>
        <span class="min-w-0 flex-1">
          <span class="block truncate text-ui font-semibold leading-5" data-testid="project-name-label">{{ name }}</span>
          <!-- Long paths lose their start, keeping the project's own folder visible. -->
          <span class="block truncate text-left font-mono text-caption leading-4 text-dim [direction:rtl]" :title="workspace.cwd" data-testid="project-header-path"
            ><bdi>{{ path }}</bdi></span
          >
        </span>
        <Icon name="chevron-down" :size="14" class="shrink-0 text-dim transition-transform" :class="sidebar.pickerOpen && 'rotate-180'" />
      </button>
    </div>

    <div
      v-if="sidebar.pickerOpen"
      id="mg-project-list"
      ref="list"
      tabindex="-1"
      role="listbox"
      :aria-label="t('Projects', '项目')"
      class="absolute inset-x-2 top-full z-30 mt-1 max-h-[55vh] overflow-y-auto rounded-xl border border-line bg-elevated py-1 shadow-pop outline-none"
      data-testid="project-list"
      @keydown="onKey"
    >
      <template v-if="supported">
        <div
          v-for="(p, i) in projects"
          :key="p.name + '\u0000' + p.cwd"
          role="option"
          :data-index="i"
          :aria-selected="i === cursor"
          class="group relative mx-1 flex cursor-pointer items-center gap-2 rounded-control py-1.5 pl-5 pr-1.5"
          :class="i === cursor ? 'bg-hover' : ''"
          data-testid="project-row"
          @mouseenter="setCursor(i)"
          @click="activate(i)"
        >
          <span class="absolute inset-y-0 left-0 flex w-5 items-center justify-center text-accent">
            <Icon v-if="p.name === workspace.project?.name && p.cwd === workspace.project?.cwd" name="check" :size="13" />
          </span>
          <span class="min-w-0 flex-1">
            <span class="flex items-center gap-1.5">
              <span class="truncate text-ui">{{ p.name }}</span>
              <span v-if="p.pinned" class="shrink-0 rounded bg-hover px-1 text-caption text-muted" data-testid="project-pinned">{{ t('pinned', '置顶') }}</span>
            </span>
            <span class="block truncate text-left font-mono text-caption text-dim [direction:rtl]" :title="p.cwd"><bdi>{{ displayPath(p.cwd, home) }}</bdi></span>
          </span>
          <RowMenu :entries="menu(p)" :label="t('Project actions', '项目操作')" testid="project-more" />
        </div>
        <div
          role="option"
          :data-index="projects.length"
          :aria-selected="cursor === projects.length"
          class="relative mx-1 mt-1 flex cursor-pointer items-center gap-2 rounded-control py-1.5 pl-5 pr-2 text-ui text-muted"
          :class="cursor === projects.length ? 'bg-hover text-fg' : ''"
          data-testid="project-add"
          @mouseenter="setCursor(projects.length)"
          @click="activate(projects.length)"
        >
          <span class="absolute inset-y-0 left-0 flex w-5 items-center justify-center"><Icon name="plus" :size="13" /></span>
          {{ t('Add project…', '添加项目…') }}
        </div>
      </template>
      <template v-else>
        <p class="px-3 pb-1 pt-1.5 text-caption text-dim">{{ t('Recent directories (this daemon has no project list)', '最近目录（该 daemon 不支持项目列表）') }}</p>
        <div
          v-for="(d, i) in dirs"
          :key="d"
          role="option"
          :data-index="i"
          :aria-selected="i === cursor"
          class="mx-1 cursor-pointer truncate rounded-control px-2 py-1.5 font-mono text-xs"
          :class="i === cursor ? 'bg-hover text-fg' : 'text-muted'"
          @mouseenter="cursor = i"
          @click="pickDir(d)"
        >
          {{ displayPath(d, home) }}
        </div>
      </template>
    </div>
  </div>
</template>
