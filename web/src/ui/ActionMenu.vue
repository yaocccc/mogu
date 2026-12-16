<script lang="ts">
export interface MenuEntry {
  id: string
  label: string
  icon: string
  disabled?: string
  divider?: boolean
  danger?: boolean
  run: (event: MouseEvent) => void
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
    ref="pop" v-model:open="open" :align="header ? 'start' : 'end'" :escape="false"
    :panel-class="header ? 'min-w-[13.5rem] p-1.5' : 'min-w-[10rem] py-1'"
  >
    <template #trigger>
      <button
        ref="button"
        :class="header ? [
          'flex h-9 max-w-full items-center gap-2 rounded-lg px-2.5 text-fg transition-colors md:hover:bg-hover max-md:h-10 max-md:gap-1.5 max-md:px-1.5',
          open && 'md:bg-hover max-md:text-accent',
        ] : [
          'rounded-control p-1 text-dim hover:bg-line hover:text-fg focus-visible:opacity-100',
          open ? 'bg-line text-fg opacity-100' : 'opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 max-md:opacity-100',
        ]"
        :title="label"
        :aria-label="header ? undefined : label"
        aria-haspopup="menu"
        :aria-expanded="open"
        :data-testid="testid"
        @click.stop="open = !open"
      >
        <slot name="icon"><Icon name="dots" :size="header ? 16 : 14" /></slot>
      </button>
    </template>
    <div role="menu" @keydown="onKey">
      <template v-for="e in entries" :key="e.id">
        <div v-if="e.divider" role="separator" class="mx-2 my-1.5 h-px bg-line" />
        <button
          role="menuitem"
          :disabled="!!e.disabled"
          :title="e.disabled"
          class="flex w-full items-center text-left outline-none enabled:hover:bg-hover focus-visible:bg-hover disabled:cursor-not-allowed disabled:opacity-50"
          :class="[
            header ? 'gap-2.5 rounded-lg px-2.5 py-2 text-control max-md:min-h-10' : 'gap-2 px-3 py-1.5 text-ui focus:bg-hover max-md:min-h-10',
            e.danger ? 'text-danger' : 'text-fg',
          ]"
          :data-testid="(header ? 'header-menu-' : 'menu-') + e.id"
          @click.stop="close(); e.run($event)"
        >
          <Icon :name="e.icon" :size="header ? 16 : 14" :class="!e.danger && 'text-muted'" />
          {{ e.label }}
        </button>
      </template>
    </div>
  </Popover>
</template>
