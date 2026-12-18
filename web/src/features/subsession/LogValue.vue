<script setup lang="ts">
import { computed, ref } from 'vue'
import { logText } from '@/lib/format'
import { t } from '@/lib/i18n'

const props = defineProps<{ label: string; value: unknown; unclipped?: boolean }>()
const expanded = ref(false)
const full = computed(() => logText(props.value))
// Bound the preview for both a single huge line and many short lines.
// Only mount the rest on demand; expansion survives a streaming update.
const preview = computed(() => full.value.slice(0, 360).split('\n', 5).join('\n'))
const clipped = computed(() => !props.unclipped && preview.value.length < full.value.length)
</script>

<template>
  <div v-if="full" class="min-w-0">
    <div class="flex items-baseline gap-2 text-caption text-dim">
      {{ label }}
      <button v-if="clipped" type="button" class="text-accent hover:underline" :aria-expanded="expanded" @click="expanded = !expanded">
        {{ expanded ? t('Collapse', '收起') : t('Show all', '展开全部') }}
      </button>
    </div>
    <pre class="whitespace-pre-wrap font-mono text-meta">{{ clipped && !expanded ? preview + '…' : full }}</pre>
  </div>
</template>
