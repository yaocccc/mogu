<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import SidebarRowsSkeleton from './SidebarRowsSkeleton.vue'
import type { HistoryPages } from './sidebarHistory'

const props = defineProps<{ page: HistoryPages; previewing: boolean; expanded: boolean; grouped?: boolean }>()
const emit = defineEmits<{ expand: []; more: []; collapse: [] }>()
const more = computed(() => props.previewing || !!props.page.next.value)

function advance() {
  if (!more.value) return emit('collapse')
  emit('expand')
  if (!props.previewing) emit('more')
}
</script>

<template>
  <div v-if="more || expanded" class="flex h-row text-ui text-muted max-md:h-10" :class="grouped && 'pl-5'">
    <button
      class="flex flex-1 items-center rounded-control pl-3 hover:bg-hover hover:text-fg"
      :class="page.appending.value && 'opacity-50'"
      data-testid="recent-load-more" :disabled="page.busy.value || page.waiting.value" @click="advance"
    >
      {{ more ? t('Load more', '加载更多') : t('Show less', '收起') }}
      <Icon name="chevron-down" :size="14" class="ml-1" :class="!more && 'rotate-180'" />
    </button>
    <button
      v-if="expanded && page.next.value"
      class="shrink-0 rounded-control px-3 hover:bg-hover hover:text-fg"
      :class="page.appending.value && 'opacity-50'"
      data-testid="recent-collapse" :disabled="page.busy.value" @click="emit('collapse')"
    >{{ t('Show less', '收起') }}</button>
  </div>
  <p v-if="page.error.value" class="pl-3 pr-5 py-1.5 text-meta text-dim">{{ t('History unavailable', '历史不可用') }}</p>
  <SidebarRowsSkeleton v-else-if="page.loading.value" :kind="grouped ? 'active' : 'recent'" :rows="1" data-testid="history-skeleton" />
</template>
