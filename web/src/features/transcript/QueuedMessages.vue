<script setup lang="ts">
import { computed } from 'vue'
import type { Tab } from '@/stores/sessions'
import { tabMeta } from '@/stores/sessions'
import { findCommand, runCommand } from '@/ext'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import { queuedTexts } from './queued'

/**
 * Messages waiting in Pi's queues, as faded bubbles at the end of the
 * conversation, in delivery order. Steering and follow-ups look the same.
 * "Take back" runs the composer's /dequeue command (also Alt+↑ in the
 * input), which moves them into the draft; read-only sessions have none.
 */
const props = defineProps<{ tab: Tab }>()
const meta = computed(() => tabMeta(props.tab))
const queued = computed(() => queuedTexts(meta.value))
const canTakeBack = computed(() => !meta.value?.readOnly && !!props.tab.session && !!findCommand('dequeue'))

function takeBack() {
  runCommand('/dequeue', props.tab)
}
</script>

<template>
  <div v-if="queued.length" class="mb-5 flex flex-col items-end gap-1" data-testid="queued">
    <div class="mb-0.5 flex items-center gap-1.5 pr-1 text-caption text-dim">
      <Icon name="clock" :size="12" class="shrink-0" />
      <span class="whitespace-nowrap" data-testid="queued-label">{{ t('Queued', '排队中') }}<template v-if="queued.length > 1"> · {{ queued.length }}</template></span>
      <template v-if="canTakeBack">
        <span aria-hidden="true">·</span>
        <button
          type="button"
          class="rounded px-1 py-px text-muted hover:bg-hover hover:text-fg focus-visible:outline focus-visible:outline-1 focus-visible:outline-accent"
          data-testid="queued-take-back"
          :title="t('Move them back into the input (Alt+↑)', '放回输入框（Alt+↑）')"
          @click="takeBack"
        >
          {{ t('Take back', '取回') }}
        </button>
      </template>
    </div>
    <div
      v-for="(text, i) in queued"
      :key="i"
      class="max-w-[85%] whitespace-pre-wrap break-words rounded-bubble rounded-br-control border border-line/60 bg-user/45 px-4 py-2 text-body text-muted sm:max-w-[80%]"
      data-testid="queued-message"
    >{{ text }}</div>
  </div>
</template>
