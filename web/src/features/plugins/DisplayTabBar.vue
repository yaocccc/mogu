<script setup lang="ts">
import { oneLine } from '@/lib/format'
import type { DisplayTab } from '@/protocol/types'

const props = defineProps<{
  tabs: DisplayTab[]; active: DisplayTab; idBase: string; label?: string
  /** The document browser reuses one scrolling panel for the active tab. */
  panelId?: string
}>()
const emit = defineEmits<{ select: [index: number] }>()

function navigate(event: KeyboardEvent, index: number) {
  if (event.isComposing || event.ctrlKey || event.altKey || event.metaKey) return
  const count = props.tabs.length
  const next = { ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: count - 1 }[event.key]
  if (typeof next !== 'number') return
  event.preventDefault()
  const target = (next + count) % count
  emit('select', target)
  const group = (event.currentTarget as HTMLElement).parentElement!
  group.querySelectorAll('button')[target]?.focus()
}
</script>

<template>
  <div role="tablist" :aria-label="label" class="flex gap-1 overflow-x-auto border-b border-line">
    <button
      v-for="(tab, i) in tabs" :id="idBase + '-tab-' + i" :key="tab.key" type="button" role="tab"
      :aria-selected="active === tab" :aria-controls="panelId ?? idBase + '-panel-' + i" :tabindex="active === tab ? 0 : -1"
      :title="oneLine(tab.title)" :data-testid="panelId && 'plugin-panel-tab'"
      class="max-w-[85%] shrink-0 truncate focus-visible:-outline-offset-2 max-md:min-h-11"
      :class="panelId ? ['rounded-lg px-3 py-2 text-ui font-medium', active === tab ? 'bg-selected text-selected-fg' : 'text-muted hover:bg-hover hover:text-fg']
        : ['min-h-7 border-b-2 px-2 py-1 hover:bg-hover', active === tab ? 'border-accent text-accent' : 'border-transparent text-muted']"
      @click.stop="emit('select', i)" @keydown="navigate($event, i)"
    ><bdi>{{ oneLine(tab.title) }}</bdi></button>
  </div>
</template>
