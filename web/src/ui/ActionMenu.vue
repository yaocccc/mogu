<script lang="ts">
export interface MenuEntry {
  id: string
  label: string
  icon: string
  disabled?: string
  run: () => void
}
</script>

<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import Icon from './Icon.vue'
import Popover from './Popover.vue'

defineProps<{ entries: MenuEntry[]; label: string; testid: string; header?: boolean }>()
const open = ref(false)
const button = ref<HTMLElement | null>(null)
const pop = ref<{ panel: HTMLElement | null } | null>(null)

const items = () => [...(pop.value?.panel?.querySelectorAll<HTMLElement>('[role="menuitem"]:not(:disabled)') ?? [])]

watch(open, async (v) => {
  if (!v) return
  await nextTick()
  items()[0]?.focus()
})

function close(refocus = false) {
  open.value = false
  if (refocus) button.value?.focus()
}

function onKey(e: KeyboardEvent) {
  const list = items()
  const i = list.indexOf(document.activeElement as HTMLElement)
  if (e.key === 'ArrowDown') list[(i + 1) % list.length]?.focus()
  else if (e.key === 'ArrowUp') list[(i - 1 + list.length) % list.length]?.focus()
  else if (e.key === 'Escape') close(true)
  else return
  e.preventDefault()
  e.stopPropagation()
}
</script>

<template>
  <Popover
    v-if="!header || entries.length"
    ref="pop" v-model:open="open" align="end" :escape="false"
    :panel-class="header ? 'min-w-[12rem] py-1' : 'min-w-[10rem] py-1'"
  >
    <template #trigger>
      <button
        ref="button"
        :class="header ? [
          'flex h-7 w-7 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg',
          open && 'bg-hover text-fg',
        ] : [
          'rounded-control p-1 text-dim hover:bg-line hover:text-fg focus-visible:opacity-100',
          open ? 'bg-line text-fg opacity-100' : 'opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 max-md:opacity-100',
        ]"
        :title="label"
        :aria-label="label"
        aria-haspopup="menu"
        :aria-expanded="open"
        :data-testid="testid"
        @click.stop="open = !open"
      >
        <Icon name="dots" :size="header ? 16 : 14" />
      </button>
    </template>
    <div role="menu" @keydown="onKey">
      <button
        v-for="e in entries"
        :key="e.id"
        role="menuitem"
        :disabled="!!e.disabled"
        :title="e.disabled"
        class="flex w-full items-center px-3 py-1.5 text-left text-ui text-fg outline-none enabled:hover:bg-hover focus:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
        :class="header ? 'gap-2.5' : 'gap-2'"
        :data-testid="(header ? 'header-menu-' : 'menu-') + e.id"
        @click.stop="close(); e.run()"
      >
        <Icon :name="e.icon" :size="14" class="shrink-0 text-muted" />
        {{ e.label }}
      </button>
    </div>
  </Popover>
</template>
