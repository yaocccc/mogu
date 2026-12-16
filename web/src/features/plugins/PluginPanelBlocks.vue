<script setup lang="ts">
import type { PluginPanelBlock } from '@/protocol/types'
import PluginSpans from './PluginSpans.vue'

defineProps<{ blocks?: PluginPanelBlock[] }>()
</script>

<template>
  <div v-if="blocks?.length" class="flex min-w-0 flex-col gap-3 text-control leading-relaxed text-fg [overflow-wrap:anywhere]">
    <template v-for="(block, i) in blocks" :key="i">
      <h3 v-if="block.kind === 'heading'" dir="auto" class="-mb-1 pt-2 text-control font-semibold first:pt-0 sm:text-[15px]">
        <PluginSpans :text="block.text ?? ''" :spans="block.spans" />
      </h3>
      <p v-else-if="block.kind === 'text'" dir="auto" class="whitespace-pre-wrap">
        <PluginSpans :text="block.text ?? ''" :spans="block.spans" />
      </p>
      <div v-else-if="block.kind === 'meter'">
        <div class="mb-1.5 flex items-baseline justify-between gap-3 text-ui">
          <span dir="auto" class="text-muted">
            <PluginSpans :text="block.text ?? ''" :spans="block.spans" />
          </span>
          <span class="shrink-0 font-medium tabular-nums">{{ Math.round((block.value ?? 0) * 100) }}%</span>
        </div>
        <div role="meter" :aria-label="block.text" :aria-valuenow="block.value ?? 0" aria-valuemin="0" aria-valuemax="1" class="h-1.5 overflow-hidden rounded-full bg-meter-track">
          <div class="h-full rounded-full bg-accent" :style="{ width: (block.value ?? 0) * 100 + '%' }" />
        </div>
      </div>
      <div v-else-if="block.kind === 'table' && block.rows?.length" class="max-w-full overflow-x-auto overscroll-x-contain rounded-lg border border-line">
        <table class="w-full text-left text-meta tabular-nums sm:text-ui">
          <thead class="bg-surface text-muted">
            <tr>
              <th v-for="(cell, j) in block.rows[0]" :key="j" scope="col" class="min-w-16 px-2 py-2 align-top font-medium sm:px-3"><bdi>{{ cell }}</bdi></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, r) in block.rows.slice(1)" :key="r" class="border-t border-line">
              <td v-for="(cell, j) in row" :key="j" class="min-w-16 px-2 py-2 align-top sm:px-3"><bdi>{{ cell }}</bdi></td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>
