<script setup lang="ts">
import { ref } from 'vue'
import type { UserBlock } from './blocks'
import type { Tab } from '@/stores/sessions'
import MessageActions from './MessageActions.vue'
import ImageStrip from './ImageStrip.vue'

/** Your message: a right-aligned bubble with its text as written, and its images. */
defineProps<{ block: UserBlock; tab: Tab | null; session: string; readonly: boolean }>()
// The actions show on hover or keyboard focus. Touch screens have no hover:
// there a tap on the bubble shows them.
const revealed = ref(false)
const touch = typeof window !== 'undefined' && !!window.matchMedia?.('(hover: none)').matches
</script>

<template>
  <div class="group relative mb-5 flex flex-col items-end gap-1.5" data-role="user" :data-id="block.item.id">
    <ImageStrip v-if="block.item.images?.length" :images="block.item.images" align="right" />
    <div
      v-if="block.item.text"
      class="max-w-[85%] whitespace-pre-wrap break-words rounded-bubble rounded-br-control bg-user px-4 py-2 text-body sm:max-w-[80%]"
      :class="block.item.error && 'ring-1 ring-danger'"
      @click="touch && (revealed = !revealed)"
    >{{ block.item.text }}</div>
    <MessageActions
      class="absolute top-full right-0 z-10 mt-0.5 transition-opacity group-hover:pointer-events-auto group-hover:opacity-100 focus-within:pointer-events-auto focus-within:opacity-100"
      :class="revealed ? 'opacity-100' : 'pointer-events-none opacity-0'"
      :item="block.item"
      :index="block.index"
      :tab="tab"
      :session="session"
      :readonly="readonly"
    />
  </div>
</template>
