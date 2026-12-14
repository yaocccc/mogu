<script setup lang="ts">
import { useHover } from '@/ui/timing'
import { computed, nextTick, ref, watch } from 'vue'
import type { PlanStep } from '@/protocol/types'
import { COLUMN_CLASS } from '@/ext'
import { useSize } from '@/lib/media'
import { oneLine, plainLines } from '@/lib/format'
import { activeTab, tabMeta } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { Icon, Popover, Spinner } from '@/ui'
import { setTodosExpanded, showCompletedPlan, todoPlan, todosExpanded } from './todos'
import { TODO_ROWS, planVisible, stepTone, todoFocus, todoScrollRow } from './history'

// The region that hosts the bottom panel also passes its tab as an attr.
defineOptions({ inheritAttrs: false })

// Match the heading to the working line's monospace "5 " or "12 " prefix.
// Steps have a separate, fixed gap so their markers never crowd the text.
const chevronStyle = computed(() => {
  const turn = tabMeta(activeTab.value)?.working?.turn ?? 1
  const digits = String(Math.max(1, turn)).length
  return { marginRight: `calc(${digits + 1}ch - 0.75rem)` }
})

const steps = computed(() => todoPlan(activeTab.value))
const plan = computed<PlanStep[]>(() => (steps.value ?? []).map(s => ({
  ...s, goal: plainLines(s.goal), status: oneLine(s.status),
})))
const focus = computed(() => todoFocus(plan.value))
const done = computed(() => plan.value.filter(s => s.status === 'completed').length)
// The scroll target can also be a pending step. Only a running step gets
// its ordinal and goal in the heading; n/n alone doesn't imply completion.
const running = computed(() => plan.value[focus.value]?.status === 'in_progress')
const count = computed(() => `${running.value ? focus.value + 1 : done.value}/${plan.value.length}`)
const complete = computed(() => !!plan.value.length && done.value === plan.value.length)
const visible = computed(() => planVisible(plan.value) && (!complete.value || showCompletedPlan.value))
const current = computed(() => running.value ? oneLine(plan.value[focus.value].goal) : '')

// Fold a finished plan without changing the user's preference for live plans.
const reviewing = ref(false)
watch([activeTab, complete, visible], () => { reviewing.value = false })
function toggle() {
  if (complete.value) reviewing.value = !reviewing.value
  else setTodosExpanded(activeTab.value, !todosExpanded(activeTab.value))
}

/** Index of the step whose detail is open, or -1. */
const { shown, enter, leave, tap, setOpen } = useHover(-1, 300)
watch(activeTab, () => {
  leave()
  shown.value = -1
})
watch(plan, () => {
  if (shown.value >= plan.value.length) shown.value = -1
})

// Size the list against a stable pane, not the transcript that shrinks
// when the list opens. Reserve the h-7 header, py-0.5 and list's mt-0.5.
const rowHeight = 28
const chrome = 28 + 4 + 2
const panel = ref<HTMLElement | null>(null)
const viewport = computed(() => panel.value?.closest('main') ?? null)
const height = useSize(viewport, 'clientHeight')
const rows = computed(() => {
  if (!height.value) return TODO_ROWS
  const budget = height.value * 0.35
  return Math.min(TODO_ROWS, Math.max(1, Math.floor((budget - chrome) / rowHeight)))
})
const expanded = computed(() => complete.value ? reviewing.value : todosExpanded(activeTab.value))
watch(expanded, open => {
  if (!open) {
    leave()
    setOpen(shown.value, false)
  }
})

// ---- keep the current step in sight ----
const list = ref<HTMLElement | null>(null)
const followKey = computed(() => (visible.value ? `${activeTab.value?.id ?? ''}:${focus.value}:${plan.value.length}` : ''))
watch([followKey, rows, expanded], async () => {
  if (!visible.value || !expanded.value) return
  await nextTick()
  if (list.value) list.value.scrollTop = todoScrollRow(focus.value, plan.value.length, rows.value) * rowHeight
}, { immediate: true, flush: 'post' })

function statusText(s: PlanStep): string {
  if (s.status === 'completed') return t('Done', '已完成')
  if (s.status === 'in_progress') return t('In progress', '进行中')
  if (s.status === 'pending') return t('Pending', '待开始')
  return s.status
}
function statusTone(s: PlanStep): string {
  if (s.status === 'completed') return 'text-success'
  if (s.status === 'in_progress') return 'text-accent'
  return 'text-muted'
}
</script>

<template>
  <section v-if="visible" ref="panel" data-testid="todo" class="min-w-0 shrink-0" :class="COLUMN_CLASS">
    <div class="px-1 py-0.5" data-testid="todo-card">
      <button
        type="button" :aria-expanded="expanded"
        class="flex h-7 w-full min-w-0 items-center rounded-control text-left text-ui font-semibold text-fg tabular-nums"
        data-testid="todo-heading" @click="toggle"
      >
        <template v-if="complete && !expanded">
          <span class="grid size-4 shrink-0 place-items-center rounded-full bg-success text-white">
            <Icon name="check" :size="11" :stroke="3" />
          </span>
          <span class="ml-2 truncate">{{ count }} {{ t('All done', '全部完成') }}</span>
        </template>
        <template v-else>
          <!-- Align the expanded arrow with the step markers below it. -->
          <span :style="chevronStyle" class="flex h-4 w-3 shrink-0 items-center justify-center font-mono text-meta font-normal text-muted" data-testid="todo-chevron" aria-hidden="true">
            <Icon name="chevron-down" :size="14" :class="expanded ? '-translate-x-0.5' : '-rotate-90 -translate-x-0.75'" />
          </span>
          <span class="text-caption font-bold tracking-wider text-accent">TODOS</span>
          <span class="ml-2 shrink-0">{{ count }}</span>
          <span v-if="!expanded && current" class="ml-2 truncate" data-testid="todo-current">{{ current }}</span>
        </template>
      </button>
      <ol
        v-if="expanded" ref="list" class="mt-0.5 snap-y snap-mandatory overflow-y-auto overscroll-contain"
        :style="{ maxHeight: rows * rowHeight + 'px' }" data-testid="todo-list"
      >
        <li
          v-for="(s, i) in plan" :key="s.id || i" class="snap-start py-px" :style="{ height: rowHeight + 'px' }"
          @mouseenter="enter(i)" @mouseleave="leave"
        >
          <Popover class="h-full" :open="shown === i" placement="top" width="18rem" @update:open="(o: boolean) => setOpen(i, o)">
            <template #trigger>
              <button
                class="flex h-full w-full min-w-0 items-center gap-2 rounded-control text-left text-ui leading-5"
                :aria-expanded="shown === i"
                :aria-label="i + 1 + '. ' + s.goal + ' · ' + statusText(s)"
                :data-status="s.status"
                data-testid="todo-step"
                @click="tap(i)"
              >
                <span class="flex h-4 w-3 shrink-0 -translate-x-px items-center justify-center text-accent" aria-hidden="true">
                  <Icon v-if="s.status === 'completed'" name="check" :size="14" :stroke="3" class="text-success" />
                  <Spinner v-else-if="s.status === 'in_progress'" class="size-3.5" />
                  <span v-else class="size-3 translate-x-px rounded-full border-[1.5px] border-dim" />
                </span>
                <span class="min-w-0 flex-1 truncate" :class="stepTone(s.status)" data-testid="todo-goal">{{ s.goal }}</span>
              </button>
            </template>
            <div class="p-3 text-meta" data-testid="todo-detail">
              <div class="flex items-center gap-2 pb-1.5">
                <span class="font-mono text-dim">#{{ i + 1 }}</span>
                <span class="font-medium" :class="statusTone(s)">{{ statusText(s) }}</span>
              </div>
              <p class="whitespace-pre-wrap break-words text-ui text-fg">{{ s.goal }}</p>
            </div>
          </Popover>
        </li>
      </ol>
    </div>
  </section>
</template>
