<script setup lang="ts">
import BelowWidgets from '@/features/notices/BelowWidgets.vue'
import { t } from '@/lib/i18n'
import type { Tab } from '@/stores/sessions'

defineProps<{ tab: Tab | null; offline?: boolean }>()
</script>

<template>
  <div class="flex min-h-6 min-w-0 items-center gap-3 px-1 pt-1.5 text-meta text-dim empty:hidden" data-testid="composer-status">
    <BelowWidgets :tab="tab" />
    <span v-if="offline" class="ml-auto shrink-0 text-warning">{{ t('Not connected', '未连接') }}</span>
  </div>
</template>
