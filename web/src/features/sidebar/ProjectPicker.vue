<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { Methods, type Project, type ProjectRef } from '@/protocol/types'
import { call } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { inWorkspace } from '@/stores/daemons'
import { browsing, projectRef, setCwd, workspace } from '@/stores/workspace'
import { baseName, displayPath } from '@/lib/format'
import { t } from '@/lib/i18n'
import { narrow } from '@/lib/media'
import { useHoldMenu } from './holdMenu'
import { ActionMenu, type MenuEntry, Icon } from '@/ui'
import { askDeleteProject, chooseProject, openProjectForm, pinProject, sidebar } from './actions'
import { keepHighlight, projectIndex } from './history'

/**
 * The project header and its inline list (pi-goui/TUI style: the list opens
 * under the header, inside the sidebar). Which project is selected is this
 * page's own state; choosing one also marks it most recently used.
 */
const holdMenu = useHoldMenu()
const trigger = ref<HTMLElement | null>(null)
const list = ref<HTMLElement | null>(null)
const home = computed(() => browsing.value.info?.home)
const projects = computed(() => browsing.value.projects)
const supported = computed(() => browsing.value.projectsSupported)
const needsSetup = computed(() => supported.value && browsing.value.projectsLoaded && projects.value.length === 0)

const name = computed(() => workspace.project?.name || (workspace.cwd ? baseName(workspace.cwd) : t('No project', '无项目')))
const path = computed(() => displayPath(workspace.cwd, home.value))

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
    document.addEventListener('mousedown', onDown, true)
    cleanup(() => document.removeEventListener('mousedown', onDown, true))
    if (!supported.value) void loadDirs()
    const i = projectIndex(projects.value, workspace.project)
    setCursor(i >= 0 ? i : 0)
    await nextTick()
    list.value?.focus({ preventScroll: true })
  },
)

function toggle() {
  if (needsSetup.value) return inWorkspace(() => openProjectForm({ setup: true }))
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
  inWorkspace(() => p ? void chooseProject(p) : openProjectForm())
}

function menu(p: Project): MenuEntry[] {
  return [
    { id: 'pin', label: p.pinned ? t('Unpin', '取消置顶') : t('Pin to top', '置顶'), icon: 'pin', run: () => inWorkspace(() => void pinProject(p)) },
    { id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => inWorkspace(() => openProjectForm({ rename: p })) },
    { id: 'delete', label: t('Remove from list…', '从列表移除…'), icon: 'trash', run: () => inWorkspace(() => askDeleteProject(p)) },
  ]
}

// Outside clicks close the list (but not clicks in a row's ⋯ menu).
function onDown(e: Event) {
  const n = e.target as Element
  if (trigger.value?.contains(n) || list.value?.contains(n) || n.closest?.('[role="menu"],[role="dialog"]')) return
  sidebar.pickerOpen = false
}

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
}
</script>

<template>
  <!-- The list floats over the sidebar below the header: opening it never
       pushes the sessions down. -->
  <div class="relative">
    <div class="mx-1 flex h-bar items-center gap-1 max-md:mx-2 max-md:h-16">
      <div
        v-if="!browsing.projectsLoaded && !workspace.cwd"
        class="min-w-0 flex-1 space-y-2 pl-3 pr-2 motion-safe:animate-pulse" aria-hidden="true" data-testid="project-skeleton"
      >
        <div class="h-3 w-1/2 rounded bg-line" />
        <div class="h-2 w-4/5 rounded bg-line" />
      </div>
      <button
        v-else
        ref="trigger"
        class="flex min-w-0 flex-1 items-center gap-2 rounded-control py-1 pl-1 pr-1 text-left hover:bg-hover"
        :class="sidebar.pickerOpen && 'bg-hover'"
        :aria-expanded="needsSetup ? undefined : sidebar.pickerOpen"
        :aria-controls="needsSetup ? undefined : 'mg-project-list'"
        :data-testid="needsSetup ? 'project-setup' : 'project-button'"
        @click="supported ? toggle() : inWorkspace(toggle)"
      >
        <span class="grid size-9 shrink-0 place-items-center rounded-card bg-(--mg-sidebar-blue)/10 text-(--mg-sidebar-blue)">
          <Icon name="folder" :size="20" :stroke="2" />
        </span>
        <span class="min-w-0 flex-1">
          <span class="flex items-center gap-1">
            <span v-if="needsSetup" class="truncate text-control font-semibold leading-5">{{ t('Set up a project', '设置项目') }}</span>
            <span v-else class="truncate text-base font-semibold leading-5" data-testid="project-name-label">{{ name }}</span>
            <Icon :name="needsSetup ? 'plus' : 'chevron-down'" :size="15" class="shrink-0" :class="sidebar.pickerOpen && 'rotate-180'" />
          </span>
          <!-- Long paths lose their start, keeping the project's own folder visible. -->
          <span class="block truncate text-left font-mono text-meta leading-5 text-muted [direction:rtl]" :title="workspace.cwd" data-testid="project-header-path"
            ><bdi>{{ path }}</bdi></span
          >
        </span>
      </button>
      <!-- Header actions (search, new session) share the project row. -->
      <slot />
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
          <ActionMenu class="max-md:absolute! max-md:right-1 max-md:[&>button]:flex max-md:[&>button]:h-10 max-md:[&>button]:w-10 max-md:[&>button]:items-center max-md:[&>button]:justify-center" :entries="menu(p)" :label="t('Project actions', '项目操作')" testid="project-more" />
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
      </template>
      <template v-else>
        <p class="px-3 pb-1 pt-1.5 text-caption text-dim">{{ t('Recent directories (this daemon has no project list)', '最近目录（该 daemon 不支持项目列表）') }}</p>
        <div
          v-for="(d, i) in dirs"
          :key="d"
          role="option"
          :data-index="i"
          :aria-selected="i === cursor"
          class="mx-1 cursor-pointer truncate rounded-control px-2 py-1.5 font-mono text-xs max-md:py-3"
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
