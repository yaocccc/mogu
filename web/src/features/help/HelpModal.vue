<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch, type WatchStopHandle } from 'vue'
import { commands } from '@/ext'
import type { Command } from '@/protocol/types'
import { activeTab, discoverCommands, sessionAction } from '@/stores/sessions'
import { messages, t } from '@/lib/i18n'
import { Modal, Spinner } from '@/ui'
import { KEY_HINTS } from './shortcuts'

/**
 * Help: the keys this web client handles, its own slash commands (from the
 * command registry) and explicitly advertised live session commands.
 */
const emit = defineEmits<{ close: [] }>()

const client = computed(() =>
  commands().filter((c) => {
    try {
      return !c.available || c.available({ tab: activeTab.value, args: '' })
    } catch {
      return true
    }
  }),
)

const sessionCommands = ref<Command[]>([])
const sessionCommandState = ref<'none' | 'loading' | 'ready' | 'failed'>('none')
let stopWatch: WatchStopHandle | undefined
onBeforeUnmount(() => { stopWatch?.(); stopWatch = undefined })
onMounted(async () => {
  const tab = activeTab.value
  const grant = sessionAction(tab, 'commands')
  if (!tab || !grant) return
  const current = () => activeTab.value === tab && sessionAction(tab, 'commands')?.key === grant.key
  sessionCommandState.value = 'loading'
  stopWatch = watch(current, () => {
    sessionCommandState.value = 'none'
    sessionCommands.value = []
  }, { flush: 'sync', once: true })
  try {
    const list = await discoverCommands(tab)
    if (!list || !current() || sessionCommandState.value !== 'loading') return
    const own = new Set(commands().map((c) => c.name))
    sessionCommands.value = list.filter((c) => c && typeof c.name === 'string' && !own.has(c.name))
    sessionCommandState.value = 'ready'
  } catch {
    if (current() && sessionCommandState.value === 'loading') sessionCommandState.value = 'failed'
  }
})
const source = messages({
  extension: ['extension', '扩展'],
  prompt: ['prompt', '提示词'],
  skill: ['skill', '技能'],
})
</script>

<template>
  <Modal :title="t('Help', '帮助')" width="40rem" @close="emit('close')">
    <div class="space-y-6 text-sm" data-testid="help">
      <section>
        <h3 class="mb-2 text-xs font-semibold tracking-wider text-dim uppercase">{{ t('Keys', '按键') }}</h3>
        <ul class="space-y-1.5">
          <li v-for="(k, i) in KEY_HINTS" :key="i" class="flex items-start gap-3">
            <span class="flex w-40 shrink-0 flex-wrap gap-1">
              <kbd v-for="key in k.keys" :key="key" class="rounded-md border border-line bg-panel px-1.5 py-0.5 font-mono text-[11.5px]">{{ key }}</kbd>
            </span>
            <span class="min-w-0 text-muted">{{ k.label() }}</span>
          </li>
        </ul>
      </section>

      <section>
        <h3 class="mb-2 text-xs font-semibold tracking-wider text-dim uppercase">{{ t('Commands', '命令') }}</h3>
        <ul class="space-y-1.5" data-testid="help-commands">
          <li v-for="c in client" :key="c.name" class="flex items-start gap-3">
            <code class="w-40 shrink-0 truncate font-mono text-[12.5px] text-accent">/{{ c.name }}<span v-if="c.args && (c.name !== 'compact' || sessionAction(activeTab, 'compactInstructions'))" class="text-dim"> {{ c.args }}</span></code>
            <span class="min-w-0 text-muted">{{ c.description() }}</span>
          </li>
        </ul>
        <p class="mt-2 text-[12px] text-dim">{{ t('Unrecognized slash text is sent as a prompt.', '无法识别的斜杠文本会作为提示词发送。') }}</p>
      </section>

      <section v-if="sessionCommandState !== 'none'">
        <h3 class="mb-2 text-xs font-semibold tracking-wider text-dim uppercase">{{ t("This session's commands", '本会话的命令') }}</h3>
        <p v-if="sessionCommandState === 'loading'" class="flex items-center gap-2 text-muted"><Spinner /> {{ t('Loading…', '正在加载…') }}</p>
        <p v-else-if="sessionCommandState === 'failed'" class="text-muted">{{ t('Session commands are unavailable', '无法获取会话命令') }}</p>
        <p v-else-if="!sessionCommands.length" class="text-muted">{{ t('None', '无') }}</p>
        <ul v-else class="space-y-1.5">
          <li v-for="c in sessionCommands" :key="c.name" class="flex items-start gap-3">
            <code class="w-40 shrink-0 truncate font-mono text-[12.5px]">/{{ c.name }}</code>
            <span class="min-w-0 flex-1 text-muted">{{ c.description }}</span>
            <span v-if="c.source" class="shrink-0 text-[11px] text-dim">{{ source(c.source) ?? c.source }}</span>
          </li>
        </ul>
      </section>
    </div>
  </Modal>
</template>
