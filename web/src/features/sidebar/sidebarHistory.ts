import { computed, onScopeDispose, shallowReactive, watch, watchEffect, type Ref } from 'vue'
import { activeHosts } from '@/stores/active'
import { connection } from '@/stores/connection'
import { daemons } from '@/stores/daemons'
import { browsing, pinned } from '@/stores/workspace'
import { onSessionDeleted } from './actions'
import { createSessionPages } from './list'
import { projectDir } from './projection'

export type HistoryPages = ReturnType<typeof createSessionPages>

/** Status and unassigned sessions use the workspace list. Each saved project
 * has its own cursor; selecting a draft or reordering projects changes none. */
export function useSidebarHistory(groupBy: Ref<'status' | 'project'>, onReset: () => void) {
  const all = createSessionPages('sidebar')
  const projects = computed(() => new Map(browsing.value.projects.map(p => [projectDir(p.cwd), p])))
  const scoped = shallowReactive(new Map<string, HistoryPages>())
  watchEffect(() => {
    if (groupBy.value !== 'project') return
    for (const [id, feed] of activeHosts) {
      if (id === daemons.current || feed.list?.rows.length) feed.loadProjects?.()
    }
  })
  const historyScope = [
    () => daemons.current, () => pinned.value?.url ?? connection.url,
    () => browsing.value.info?.startedAt, () => browsing.value.info?.pid,
  ] as const
  let attached = false
  let statusDepth = 1
  watch(historyScope, () => {
    attached = false
    statusDepth = 1
    all.reset()
    for (const page of scoped.values()) page.reset()
    onReset()
  })
  // No project borrows the existing global pages. Its Load more must not
  // advance the status view, even if the user switches back mid-request.
  function collapse(page: HistoryPages) {
    const depth = page === all && groupBy.value === 'project' ? statusDepth : 1
    page.pages.value = page.pages.value.slice(0, depth)
  }
  watch(groupBy, mode => {
    if (mode === 'project') {
      statusDepth = Math.max(1, all.pages.value.length)
      return
    }
    all.pages.value = all.pages.value.slice(0, statusDepth)
    if (attached && all.busy.value) {
      all.detach()
      void all.attach({ cwd: '' }, pinned.value?.call)
    }
  })

  // A guest chat can move the same workspace between foreground and background.
  watch(
    [...historyScope, () => pinned.value, () => pinned.value?.call, () => pinned.value ? null : connection.generation,
      () => pinned.value ? null : connection.state],
    (_, __, cleanup) => {
      attached = false
      all.detach()
      for (const page of scoped.values()) page.detach()
      const pin = pinned.value
      if (pin ? !pin.call : connection.state !== 'open') return
      const timer = setTimeout(() => {
        attached = true
        void all.attach({ cwd: '' }, pin?.call)
        for (const [dir, page] of scoped) void page.attach({ projectCwd: projects.value.get(dir)!.cwd }, pin?.call)
      }, 150)
      cleanup(() => clearTimeout(timer))
    },
    { immediate: true },
  )
  watch([groupBy, projects], ([mode, roots]) => {
    for (const [dir, page] of scoped) {
      if (mode === 'project' && roots.has(dir)) continue
      page.reset()
      scoped.delete(dir)
    }
    if (mode !== 'project') return
    for (const [dir, project] of roots) {
      if (scoped.has(dir)) continue
      const page = createSessionPages('sidebar')
      scoped.set(dir, page)
      if (attached) void page.attach({ projectCwd: project.cwd }, pinned.value?.call)
    }
  }, { immediate: true })
  onSessionDeleted(matches => {
    if (pinned.value) return
    all.remove(matches)
    for (const page of scoped.values()) page.remove(matches)
  })
  onScopeDispose(() => {
    all.reset()
    for (const page of scoped.values()) page.reset()
  })
  watch(() => browsing.value.historyVersion, (_, __, cleanup) => {
    // Attach covers hints up to dispatch but not hints while a reply is pending.
    if (!attached) return
    const timer = setTimeout(() => {
      void all.refresh()
      for (const page of scoped.values()) void page.refresh()
    }, 150)
    cleanup(() => clearTimeout(timer))
  })

  function pageFor(info: { projectCwd?: string; cwd: string }) {
    return scoped.get(projectDir(info.projectCwd || info.cwd)) ?? all
  }
  const history = computed(() => {
    if (groupBy.value === 'status') return all.sessions.value
    // A project query may also match a checkout's actual cwd. Only its
    // recorded owner may publish that row, even if both roots are saved.
    return [all, ...scoped.values()].flatMap(page => page.sessions.value.filter(row => pageFor(row) === page))
  })
  async function loadMore(page: HistoryPages) {
    // An unfiltered page can belong entirely to other groups. Skip those
    // pages on explicit demand only, bounding the work per click.
    for (let i = 0; i < 5; i++) {
      const before = page.pages.value.length
      await page.more()
      if (groupBy.value !== 'project' || !page.next.value || page.waiting.value || page.busy.value
        || page.pages.value.length !== before + 1 || page.pages.value[before].sessions?.some(row => pageFor(row) === page)) return
    }
  }
  return { all, projects, scoped, history, pageFor, collapse, loadMore }
}
