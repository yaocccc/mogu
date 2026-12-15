<script setup lang="ts">
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'

/**
 * The heading of a sidebar section (Active, Recent): the whole row folds the
 * list below it. Hover reveals the chevron next to the label; the count
 * stays at the far right.
 */
const props = defineProps<{ id: string; label: string; count?: number | string; folded: boolean }>()
const emit = defineEmits<{ toggle: [] }>()
</script>

<template>
  <h2 class="pt-3" :data-testid="props.id + '-heading'">
    <button
      class="group/h flex h-7 w-full max-md:h-10 items-center rounded-control pl-4 pr-2.5 text-left text-caption font-semibold uppercase tracking-wider text-dim hover:text-muted"
      :aria-expanded="!folded"
      :title="folded ? t('Expand', '展开') : t('Collapse', '收起')"
      :data-testid="props.id + '-fold'"
      @click="emit('toggle')"
    >
      <span class="min-w-0 truncate" :data-testid="props.id + '-label'">{{ label }}</span>
      <Icon
        :name="folded ? 'chevron-right' : 'chevron-down'"
        :size="12"
        class="ml-1 shrink-0 opacity-0 transition-opacity group-hover/h:opacity-100"
        aria-hidden="true"
      />
      <span v-if="count" class="ml-auto shrink-0 font-normal normal-case tracking-normal tabular-nums" :data-testid="props.id + '-count'">{{ count }}</span>
    </button>
  </h2>
</template>
