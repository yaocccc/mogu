<script setup lang="ts">
import { computed } from 'vue'
import { COLUMN_CLASS } from '@/ext'
import { t } from '@/lib/i18n'
import { nativeHandoff, routeLabel } from '@/stores/routes'
import type { Tab } from '@/stores/sessions'
import { composer, previewKey, selectedModelRoute } from './state'

const props = defineProps<{ tab: Tab | null }>()
const hint = computed(() => {
  const tab = props.tab
  if (!tab?.session || tab.phase !== 'ready' || !nativeHandoff()) return ''
  const meta = tab.snapshot?.meta
  const source = meta?.source === 'mixed'
    ? composer.previews[previewKey(tab)]?.routes?.find(r => r.routeId === meta.activeRoute)?.backendId
    : meta?.source
  const next = selectedModelRoute(tab)
  if (!source || !next?.available || !next.backendId || next.backendId === source) return ''
  const target = routeLabel(next.backendId)
  return t(`Next send → ${target} · New session with history excerpt · Reconnecting won't follow the queued handoff`, `下次发送 → ${target} · 新建会话并带上历史节选 · 重连后不跟随原排队交接`)
})
</script>

<template>
  <div v-if="hint" class="shrink-0" :class="COLUMN_CLASS">
    <div class="truncate px-1 pt-1 text-meta text-muted" data-testid="handoff-hint" :title="hint">{{ hint }}</div>
  </div>
</template>
