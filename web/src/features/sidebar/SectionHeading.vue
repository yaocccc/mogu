<script setup lang="ts">
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'

const props = defineProps<{ id: string; label: string; count?: number | string; folded: boolean }>()
const emit = defineEmits<{ toggle: [] }>()
</script>

<template>
  <h2 class="py-1" :data-testid="props.id + '-heading'">
    <button
      class="flex h-9 w-full items-center gap-2 rounded-control pl-3 pr-2.5 text-left text-control font-semibold text-muted hover:bg-hover max-md:h-10 max-md:pr-3"
      :aria-expanded="!folded"
      :title="folded ? t('Expand', '展开') : t('Collapse', '收起')"
      :data-testid="props.id + '-fold'"
      @click="emit('toggle')"
    >
      <span class="min-w-0 truncate" :data-testid="props.id + '-label'">{{ label }}</span>
      <span v-if="count" class="shrink-0 rounded-md bg-hover px-1.5 text-meta font-semibold tabular-nums" :data-testid="props.id + '-count'">{{ count }}</span>
      <Icon name="chevron-down" :size="15" class="ml-auto shrink-0" :class="folded && '-rotate-90'" />
    </button>
  </h2>
</template>
