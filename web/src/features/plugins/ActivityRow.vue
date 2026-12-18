<script lang="ts">
import { provide, reactive, type InjectionKey } from 'vue'

const foldsKey: InjectionKey<Set<string>> = Symbol('activity-folds')

/** Keep nested rows open across body remounts, within a display or page. */
export function provideActivityFolds() {
  const folds = reactive(new Set<string>())
  provide(foldsKey, folds)
  return folds
}
</script>

<script setup lang="ts">
import { computed, inject } from 'vue'
import Icon from '@/ui/Icon.vue'

const props = defineProps<{ foldKey: string; expandable: boolean; preview?: string }>()
const folds = inject(foldsKey, () => reactive(new Set<string>()), true)
const open = computed(() => props.expandable && folds.has(props.foldKey))
function toggle() {
  if (!props.expandable) return
  if (open.value) folds.delete(props.foldKey)
  else folds.add(props.foldKey)
}
</script>

<template>
  <div class="min-w-0">
    <!-- The optional action and the selectable body are outside the disclosure button. -->
    <div class="flex min-w-0 items-center gap-1">
      <component
        :is="expandable ? 'button' : 'div'" :type="expandable ? 'button' : undefined" :aria-expanded="expandable ? open : undefined"
        class="flex min-w-0 flex-1 items-baseline gap-x-2 rounded-control py-0.5 text-left"
        :class="[open ? 'flex-wrap' : 'whitespace-nowrap', expandable && 'hover:bg-hover focus-visible:-outline-offset-2']"
        data-activity-head @click="toggle"
      >
        <Icon v-if="expandable" :name="open ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 self-center text-dim" />
        <span v-else class="w-3 shrink-0" />
        <slot name="marker" />
        <span data-display-title class="min-w-0" :class="open ? 'whitespace-pre-wrap' : 'truncate'"><slot /></span>
        <span v-if="preview && !open" data-activity-preview data-display-hint class="min-w-0 flex-1 truncate text-muted" :title="preview">
          <slot name="preview">{{ preview }}</slot>
        </span>
        <slot name="meta" />
      </component>
      <slot name="action" />
    </div>
    <div v-if="open" data-activity-body class="mt-1 space-y-1.5 pl-5">
      <slot name="body" />
    </div>
  </div>
</template>
