<script setup lang="ts">
import { computed } from 'vue'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'
import type { MessageAction } from '@/ext'
import { messageActions } from './actions'
import { Icon } from '@/ui'

/** Hover actions of a message (Copy, Fork from here, … registered by features). */
const props = defineProps<{ item: Item; index: number; tab: Tab | null; session: string; readonly: boolean }>()
const ctx = computed(() => ({ item: props.item, index: props.index, tab: props.tab, session: props.session, readonly: props.readonly }))
const actions = computed(() => messageActions(ctx.value))
function run(a: MessageAction) {
  void a.run(ctx.value)
}
</script>

<template>
  <div v-if="actions.length" class="flex select-none gap-0.5" data-testid="message-actions">
    <button
      v-for="a in actions"
      :key="a.id"
      class="flex items-center gap-1 rounded-control px-1.5 py-0.5 text-meta text-dim hover:bg-hover hover:text-fg"
      :data-action="a.id"
      @click="run(a)"
    >
      <Icon v-if="a.icon" :name="a.icon" :size="12" />{{ a.label() }}
    </button>
  </div>
</template>
