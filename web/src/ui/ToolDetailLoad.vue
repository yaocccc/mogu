<script setup lang="ts">
import { ref, watch } from 'vue'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'
import { loadToolDetails } from '@/stores/sessionHistory'
import { t } from '@/lib/i18n'
import Spinner from './Spinner.vue'

// Mounted only in place of a tool body or detail page, never on the folded
// header. A running card may still be open on its auto-close timer at finish.
const props = defineProps<{ item: Item; tab?: Tab | null; automatic?: boolean }>()
const state = ref<'idle' | 'loading' | 'failed'>('idle')
const request = ref(0)
watch([() => props.item, () => props.tab, request], ([item, tab, clicked], _, onCleanup) => {
  if (props.automatic && !clicked) {
    state.value = 'idle'
    return
  }
  state.value = 'loading'
  let cancelled = false
  let timer: ReturnType<typeof setTimeout> | undefined
  onCleanup(() => { cancelled = true; clearTimeout(timer) })
  // A finishing tool can race the next assistant patch. Restart from byte
  // zero only while this same card/page is still explicitly open.
  async function load(attempt: number) {
    const result = await loadToolDetails(tab, item)
    if (cancelled || result === 'loaded') return
    if (result === 'conflict' && attempt < 3) timer = setTimeout(() => load(attempt + 1), 350)
    else state.value = 'failed'
  }
  void load(0)
}, { immediate: true })
</script>

<template>
  <div class="flex items-center gap-2 px-3 py-2 text-meta text-muted" role="status" data-testid="tool-load">
    <template v-if="state === 'loading'">
      <span class="flex w-4 shrink-0 justify-center"><Spinner /></span>
      {{ t('Loading tool details…', '正在加载工具详情…') }}
    </template>
    <template v-else>
      <span v-if="state === 'failed'">{{ t('Could not load tool details.', '无法加载工具详情。') }}</span>
      <button class="text-accent hover:underline" @click="request++">{{ state === 'failed' ? t('Retry', '重试') : t('Load tool details', '加载工具详情') }}</button>
    </template>
  </div>
</template>
