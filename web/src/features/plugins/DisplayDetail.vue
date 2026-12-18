<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ToolCardProps } from '@/ext'
import { oneLine, prettyJSON } from '@/lib/format'
import { t } from '@/lib/i18n'
import { deferredCard, statusTitle, toolStatus } from '@/lib/toolStatus'
import { currentTool } from '@/stores/sessionHistory'
import { copy } from '@/stores/ui'
import { Button } from '@/ui'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { displayText, openSubsession } from './display'
import DisplayBlocks from './DisplayBlocks.vue'
import DisplayTimer from './DisplayTimer.vue'
import PluginSpans from './PluginSpans.vue'

const props = defineProps<ToolCardProps>()
const item = computed(() => currentTool(props.tab, props.item))
const display = computed(() => item.value.display)
const status = computed(() => toolStatus(item.value))
const raw = ref(false)
const payload = computed(() => {
  const { arguments: args, text, details } = item.value
  return prettyJSON({ arguments: args, text, details })
})
</script>

<template>
  <ToolDetailLoad v-if="item.toolSummary || deferredCard(item)" :item="item" :tab="tab" />
  <div v-else class="space-y-3 p-4 text-control [overflow-wrap:anywhere]" data-testid="tool-detail">
    <div class="flex flex-wrap items-center gap-2 text-meta">
      <span class="font-mono">{{ item.toolName }}</span>
      <span :data-status="status" :class="status === 'error' ? 'text-danger' : 'text-muted'">{{ statusTitle(status) }}</span>
      <span v-if="display" class="text-muted">{{ oneLine(display.plugin) }}</span>
      <Button v-if="display" size="sm" variant="ghost" class="ml-auto" :aria-pressed="raw" data-display-raw @click="raw = !raw">
        {{ raw ? t('Show view', '查看视图') : t('Show raw', '查看原始内容') }}
      </Button>
    </div>
    <template v-if="display && !raw">
      <div class="flex flex-wrap items-baseline gap-2 font-medium">
        <PluginSpans :text="displayText(display.title)" :spans="display.title" />
        <PluginSpans :text="displayText(display.badge)" :spans="display.badge" />
        <DisplayTimer v-if="display.timer" :timer="display.timer" />
      </div>
      <DisplayBlocks :blocks="display.detail?.length ? display.detail : display.blocks" :open-row="row => openSubsession({ ...props, item }, row, true)" />
    </template>
    <template v-else>
      <Button size="sm" variant="ghost" icon="copy" @click="copy(payload)">{{ t('Copy', '复制') }}</Button>
      <pre class="overflow-auto whitespace-pre-wrap rounded-control bg-code p-3 font-mono text-meta">{{ payload }}</pre>
    </template>
  </div>
</template>
