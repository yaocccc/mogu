<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'
import type { MenuEntry } from './history'

/**
 * The ⋯ menu of a sidebar row. The shared Popover keeps it inside the
 * window and above the scrolling sidebar. Entries are plain text; none is red.
 */
defineProps<{ entries: MenuEntry[]; label?: string; testid?: string }>()
const open = ref(false)
const button = ref<HTMLElement | null>(null)
const pop = ref<{ panel: HTMLElement | null } | null>(null)

const items = () => [...(pop.value?.panel?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])]

watch(open, async (v) => {
  if (!v) return
  await nextTick()
  items()[0]?.focus()
})

function close(refocus = false) {
  open.value = false
  if (refocus) button.value?.focus()
}

function run(e: MenuEntry) {
  close()
  e.run()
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
  <Popover ref="pop" v-model:open="open" align="end" :escape="false" panel-class="min-w-[10rem] py-1">
    <template #trigger>
      <button
        ref="button"
        class="rounded-control p-1 text-dim hover:bg-line hover:text-fg focus-visible:opacity-100"
        :class="open ? 'bg-line text-fg opacity-100' : 'opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 max-md:opacity-100'"
        :title="label ?? t('More', '更多')"
        :aria-label="label ?? t('More', '更多')"
        aria-haspopup="menu"
        :aria-expanded="open"
        :data-testid="testid"
        @click.stop="open = !open"
      >
        <Icon name="dots" :size="14" />
      </button>
    </template>
    <div role="menu" @keydown="onKey">
      <button
        v-for="e in entries"
        :key="e.id"
        role="menuitem"
        class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-ui text-fg outline-none hover:bg-hover focus:bg-hover"
        :data-testid="'menu-' + e.id"
        @click.stop="run(e)"
      >
        <Icon :name="e.icon" :size="14" class="shrink-0 text-muted" />
        {{ e.label }}
      </button>
    </div>
  </Popover>
</template>
