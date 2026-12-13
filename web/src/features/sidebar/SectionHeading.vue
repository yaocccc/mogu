<script setup lang="ts">
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'

/**
 * The heading of a sidebar section (Active, Recent): the whole row folds the
 * list below it. The chevron sits in the 20px gutter (so the label keeps the
 * sidebar's text column), quiet at rest and clear on hover, focus or when
 * folded; the number of sessions in the section is on the right.
 */
const props = defineProps<{ id: string; label: string; count: number; folded: boolean }>()
const emit = defineEmits<{ toggle: [] }>()
</script>

<template>
  <h2 class="pt-3" :data-testid="props.id + '-heading'">
    <button
      class="group/h relative flex h-7 w-full max-md:h-10 items-center rounded-control pl-5 pr-2.5 text-left text-caption font-semibold uppercase tracking-wider text-dim hover:text-muted"
      :aria-expanded="!folded"
      :title="folded ? t('Expand', '展开') : t('Collapse', '收起')"
      :data-testid="props.id + '-fold'"
      @click="emit('toggle')"
    >
      <span class="absolute inset-y-0 left-0 flex w-5 items-center justify-center" aria-hidden="true">
        <Icon
          :name="folded ? 'chevron-right' : 'chevron-down'"
          :size="12"
          class="transition-opacity"
          :class="folded ? 'opacity-100' : 'opacity-50 group-hover/h:opacity-100 group-focus-visible/h:opacity-100 max-md:opacity-100'"
        />
      </span>
      <span class="min-w-0 flex-1 truncate" :data-testid="props.id + '-label'">{{ label }}</span>
      <span v-if="count" class="shrink-0 font-normal normal-case tracking-normal tabular-nums" :data-testid="props.id + '-count'">{{ count }}</span>
    </button>
  </h2>
</template>
