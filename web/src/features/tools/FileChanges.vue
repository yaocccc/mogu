<script setup lang="ts">
import { computed } from 'vue'
import type { Item } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { detailsOf } from './util'
import { fileChanges, filePatch, fileStatus } from './fileChanges'
import DiffView from './DiffView.vue'

const props = defineProps<{ item: Item; preview?: boolean }>()
const files = computed(() => fileChanges(props.item))
const visible = computed(() => (props.preview ? files.value.slice(0, 4) : files.value).map(filePatch))
const hidden = computed(() => files.value.length - visible.value.length)
</script>

<template>
  <section class="min-w-0 divide-y divide-line bg-code" data-testid="file-changes">
    <p class="px-3 py-1.5 text-meta" :class="item.error ? 'text-danger' : item.running || !item.hasResult ? 'text-muted' : 'text-success'">
      {{ fileStatus(item) }}
    </p>
    <p v-if="!files.length" class="px-3 py-1.5 text-meta text-muted">
      {{ detailsOf(item).deferred ? t('Large patch · available in history', '大补丁 · 完整差异稍后从历史加载') : t('No file details recorded', '未记录文件明细') }}
    </p>
    <div v-for="(file, i) in visible" :key="i" data-testid="file-change">
      <div class="flex flex-wrap items-baseline gap-x-2 px-3 py-1.5 text-meta">
        <span v-if="file.label" class="text-muted">{{ file.label }}</span>
        <bdi class="min-w-0 flex-1 font-mono [overflow-wrap:anywhere]">{{ file.name }}</bdi>
        <span v-if="file.added || file.removed" class="space-x-1 font-mono text-caption tabular-nums">
          <span class="text-success">+{{ file.added }}</span>
          <span class="text-danger">−{{ file.removed }}</span>
        </span>
      </div>
      <DiffView v-if="file.rows.length && !(preview && item.error)" :rows="file.rows" :limit="preview ? 8 : 0" />
    </div>
    <p v-if="hidden" class="px-3 py-1.5 text-caption text-muted">… {{ t(hidden + ' more files', '另有 ' + hidden + ' 个文件') }}</p>
  </section>
</template>
