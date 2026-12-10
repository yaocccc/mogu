<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import type { PlanStep } from '@/protocol/types'
import { activeTab, tabMeta } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'
import { TODO_ROWS, planVisible, stepTone, todoFocus, todoScrollRow } from './history'

/**
 * Todo: the current session's plan steps (update_plan, SessionMeta.plan).
 * Every step is listed on one line, cut with an ellipsis; hovering (or
 * tapping) a step shows its full goal and status. Completed steps are
 * faded, not struck through. Hidden when there is none or every step is
 * done.
 *
 * The list shows at most TODO_ROWS whole rows: its height is a whole number
 * of rows and scrolling snaps to rows, so no half line ever shows. It keeps
 * the step in progress in sight (else the first one not done), with the
 * step before it above; it follows again only when that step changes, so a
 * list scrolled by hand stays where it was put.
 */
const plan = computed<PlanStep[]>(() => tabMeta(activeTab.value)?.plan ?? [])
const visible = computed(() => planVisible(plan.value))
const done = computed(() => plan.value.filter((s) => s.status === 'completed').length)

/** Index of the step whose detail is open, or -1. */
const shown = ref(-1)
const pinned = ref(false)
let hover: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => clearTimeout(hover))
watch(plan, () => {
  if (shown.value >= plan.value.length) shown.value = -1
})

function enter(i: number) {
  clearTimeout(hover)
  if (pinned.value && shown.value !== i) pinned.value = false
  hover = setTimeout(() => (shown.value = i), 300)
}
function leave() {
  clearTimeout(hover)
  if (!pinned.value) shown.value = -1
}
function tap(i: number) {
  clearTimeout(hover)
  pinned.value = !(pinned.value && shown.value === i)
  shown.value = pinned.value ? i : -1
}
function setOpen(i: number, open: boolean) {
  if (open) shown.value = i
  else if (shown.value === i) {
    shown.value = -1
    pinned.value = false
  }
}

// ---- keep the current step in sight ----
const list = ref<HTMLElement | null>(null)
const focus = computed(() => todoFocus(plan.value))
const followKey = computed(() => (visible.value ? `${activeTab.value?.id ?? ''}:${focus.value}:${plan.value.length}` : ''))
const maxHeight = `calc(var(--todo-row) * ${TODO_ROWS})`
async function follow() {
  await nextTick()
  const el = list.value
  const row = (el?.firstElementChild as HTMLElement | null)?.offsetHeight ?? 0
  if (!el || !row) return
  el.scrollTop = todoScrollRow(focus.value, plan.value.length) * row
}
watch(followKey, (k) => k && void follow(), { immediate: true, flush: 'post' })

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
  <!-- --todo-row is the height of one step (taller on phones); the list is
       at most TODO_ROWS of them and snaps to rows. -->
  <section v-if="visible" class="border-t border-line px-2 pb-2 pt-2.5 [--todo-row:28px] max-md:[--todo-row:36px]" data-testid="todo">
    <h2 class="flex h-6 items-center pl-5 pr-2.5 text-caption font-semibold uppercase tracking-wider text-dim" data-testid="todo-heading">
      <span class="flex-1">{{ t('Todo', '待办') }}</span>
      <span class="font-normal normal-case tracking-normal tabular-nums">{{ done }}/{{ plan.length }}</span>
    </h2>
    <ol ref="list" class="snap-y snap-mandatory overflow-y-auto overscroll-contain" :style="{ maxHeight }" data-testid="todo-list">
      <li v-for="(s, i) in plan" :key="s.id || i" class="snap-start" @mouseenter="enter(i)" @mouseleave="leave">
        <Popover :open="shown === i" placement="top" width="18rem" @update:open="(o: boolean) => setOpen(i, o)">
          <template #trigger>
            <button
              class="relative flex h-[var(--todo-row)] w-full min-w-0 items-center rounded-control pl-5 pr-2.5 text-left text-ui hover:bg-hover"
              :class="shown === i && 'bg-hover'"
              :aria-expanded="shown === i"
              :aria-label="i + 1 + '. ' + s.goal + ' · ' + statusText(s)"
              :data-status="s.status"
              data-testid="todo-step"
              @click="tap(i)"
            >
              <span class="absolute inset-y-0 left-0 flex w-5 items-center justify-center" aria-hidden="true">
                <Icon v-if="s.status === 'completed'" name="check" :size="13" class="text-dim" />
                <span v-else-if="s.status === 'in_progress'" class="h-2 w-2 rounded-full bg-accent animate-pulse-soft" />
                <span v-else class="h-2.5 w-2.5 rounded-full border border-dim" />
              </span>
              <span class="min-w-0 flex-1 truncate" :class="stepTone(s.status)" data-testid="todo-goal">{{ i + 1 }}. {{ s.goal }}</span>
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
  </section>
</template>
