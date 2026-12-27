<script setup lang="ts">
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'

const props = defineProps<{ id: string; label: string; count?: number | string; folded: boolean; hideChevron?: boolean }>()
const emit = defineEmits<{ toggle: [] }>()
</script>

<template>
  <h2 class="group/heading flex shrink-0 items-center py-1" :data-testid="props.id + '-heading'">
    <button
      class="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-control pl-3 pr-2.5 text-left text-ui font-medium text-muted hover:bg-hover max-md:h-10 max-md:pr-3"
      :aria-expanded="!folded"
      :title="folded ? t('Expand', '展开') : t('Collapse', '收起')"
      :data-testid="props.id + '-fold'"
      @click="emit('toggle')"
    >
      <span class="min-w-0 truncate" :data-testid="props.id + '-label'">{{ label }}</span>
      <span v-if="count" class="shrink-0 rounded-md bg-hover px-1.5 text-meta font-semibold tabular-nums" :data-testid="props.id + '-count'">{{ count }}</span>
      <Icon v-if="!hideChevron" name="chevron-down" :size="15" class="shrink-0" :class="folded ? '-rotate-90' : 'opacity-0 group-hover/heading:opacity-100 group-focus-within/heading:opacity-100'" />
    </button>
    <slot />
  </h2>
</template>
