<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ToolCardProps } from '@/ext'
import { currentTool } from '@/stores/sessionHistory'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { tabBySession } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { copyText } from '@/lib/clipboard'
import { prettyJSON } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Button, Icon } from '@/ui'
import { DETAIL_PAGES } from './sections'
import SectionList from './SectionList.vue'

/**
 * The details page of ask_question, update_plan, the web tools and
 * obs_recall. It follows the live item while the tool streams and keeps the
 * raw arguments and details one click away.
 */
const props = defineProps<ToolCardProps>()
const sourceTab = computed(() => props.tab ?? (props.session ? tabBySession(props.session) : null))
const cur = computed(() => currentTool(sourceTab.value, props.item))
const sections = computed(() => (DETAIL_PAGES[cur.value.toolName ?? ''] ?? (() => []))(cur.value))
const raw = ref(false)

async function copy(text: string) {
  const ok = await copyText(text)
  toast(ok ? 'success' : 'error', ok ? t('Copied', '已复制') : t('Copy failed', '复制失败'), { ms: 1500 })
}
</script>

<template>
  <ToolDetailLoad v-if="cur.toolSummary" :item="cur" :tab="sourceTab" />
  <div v-else class="space-y-4 p-4" data-testid="tool-detail" :data-tool="cur.toolName">
    <div class="flex items-center gap-2 text-meta">
      <span class="rounded-control bg-hover px-1.5 py-0.5 font-mono font-medium">{{ cur.toolName }}</span>
      <span v-if="cur.error" class="flex items-center gap-1 text-danger"><Icon name="alert" :size="12" />{{ t('Failed', '失败') }}</span>
    </div>
    <SectionList :sections="sections" />
    <div class="border-t border-line pt-3">
      <button class="flex items-center gap-1 text-meta text-muted hover:text-fg" :aria-expanded="raw" @click="raw = !raw">
        <Icon :name="raw ? 'chevron-down' : 'chevron-right'" :size="12" />{{ t('Raw arguments and details', '原始参数与详情') }}
      </button>
      <div v-if="raw" class="mt-2 space-y-2">
        <div class="flex justify-end">
          <Button size="sm" variant="ghost" icon="copy" @click="copy(prettyJSON({ arguments: cur.arguments, details: cur.details }))">{{ t('Copy', '复制') }}</Button>
        </div>
        <pre class="max-h-96 overflow-auto rounded-control border border-line bg-code px-3 py-2 font-mono text-meta whitespace-pre-wrap break-words">{{ prettyJSON({ arguments: cur.arguments, details: cur.details }) }}</pre>
      </div>
    </div>
  </div>
</template>
