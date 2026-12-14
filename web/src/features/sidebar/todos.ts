import { reactive, watch } from 'vue'
import type { ExtensionView, PlanStep } from '@/protocol/types'
import { planPlacement } from '@/stores/daemon'
import { sessions, tabMeta, type Tab } from '@/stores/sessions'

// Disclosure is per tab, in memory only: a new tab starts collapsed and a
// closed tab's entry is dropped with it.
const expandedTabs = reactive(new Set<string>())

export function todosExpanded(tab?: Tab | null): boolean {
  return !!tab && expandedTabs.has(tab.id)
}

export function setTodosExpanded(tab: Tab | null | undefined, open: boolean): void {
  if (!tab) return
  if (open) expandedTabs.add(tab.id)
  else expandedTabs.delete(tab.id)
}

watch(() => sessions.tabs.map(tab => tab.id), ids => {
  const live = new Set(ids)
  for (const id of expandedTabs) if (!live.has(id)) expandedTabs.delete(id)
})

const maxDataBytes = 16 * 1024
const encoder = new TextEncoder()

function validSteps(data: unknown): PlanStep[] | undefined {
  if (!data || typeof data !== 'object' || !('steps' in data) || !Array.isArray(data.steps)) return
  // The transport has already parsed the JSON. Bound the whole payload,
  // including unknown fields, not just the number of characters in goals.
  try {
    const raw = JSON.stringify(data)
    if (raw.length > maxDataBytes || encoder.encode(raw).length > maxDataBytes) return
  } catch {
    return // excessive nesting
  }
  const ids = new Set<string>()
  for (const step of data.steps) {
    if (!step || typeof step.id !== 'string' || !step.id || ids.has(step.id) ||
        typeof step.goal !== 'string' || !step.goal ||
        !['pending', 'in_progress', 'completed'].includes(step.status)) return
    ids.add(step.id)
  }
  return data.steps
}

// Snapshot meta is replaced wholesale. Don't revalidate unchanged views
// for transcript-only patches or when the panel and timer read the same tab.
const decoded = new WeakMap<ExtensionView[], PlanStep[] | null>()

export function todoPlan(tab?: Tab | null): PlanStep[] | undefined {
  const meta = tabMeta(tab)
  const views = meta?.extensions
  if (Array.isArray(views)) {
    let steps = decoded.get(views)
    if (steps === undefined) {
      for (const view of views) {
        if (view?.renderer !== 'todos') continue
        steps = validSteps(view.data)
        if (steps) break // [] explicitly clears the plan
      }
      decoded.set(views, steps ?? null)
    }
    if (steps) return steps
  }
  return meta?.plan && planPlacement.value ? meta.plan : undefined
}

/** How long a fully completed plan stays before it hides. */
export const PLAN_LINGER_MS = 5000

// Only completed plans need a key. Switching tabs or receiving a fresh
// revision with identical steps must not restart the countdown.
function completedKey(tab: Tab): string {
  const plan = todoPlan(tab)
  return plan?.length && plan.every(s => s.status === 'completed')
    ? JSON.stringify(plan.map(s => [s.id, s.goal])) : ''
}
const timers = new Map<string, { key: string; timer: ReturnType<typeof setTimeout> }>()
const expired = reactive(new Map<string, string>())

watch(() => new Map(sessions.tabs.map(tab => [tab.id, completedKey(tab)])), plans => {
  for (const [id, cur] of timers) {
    if (plans.get(id) === cur.key) continue
    clearTimeout(cur.timer)
    timers.delete(id)
    expired.delete(id)
  }
  for (const [id, key] of plans) {
    if (!key || timers.has(id)) continue
    timers.set(id, { key, timer: setTimeout(() => expired.set(id, key), PLAN_LINGER_MS) })
  }
}, { immediate: true })

/** planExpired: the tab's completed plan has had its few seconds. */
export function planExpired(tab?: Tab | null): boolean {
  return !!tab && expired.has(tab.id) && expired.get(tab.id) === completedKey(tab)
}
