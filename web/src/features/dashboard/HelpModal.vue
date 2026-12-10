<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { commands } from '@/ext'
import { Methods } from '@/protocol/types'
import type { Command } from '@/protocol/types'
import { call, isOpen } from '@/stores/connection'
import { activeTab } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { Modal, Spinner } from '@/ui'
import { KEY_HINTS } from './shortcuts'

/**
 * Help: the keys this web client handles, its own slash commands (from the
 * command registry) and, for a running session, Pi's commands
 * (session.commands). Other text after "/" is sent to Pi as a prompt.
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

const pi = ref<Command[]>([])
const piState = ref<'none' | 'loading' | 'ready' | 'failed'>('none')
onMounted(async () => {
  const session = activeTab.value?.session
  if (!session || !isOpen()) return
  piState.value = 'loading'
  try {
    const v = await call(Methods.SessionCommands, { session })
    const own = new Set(client.value.map((c) => c.name))
    pi.value = (v?.commands ?? []).filter((c) => c && typeof c.name === 'string' && !own.has(c.name))
    piState.value = 'ready'
  } catch {
    piState.value = 'failed'
  }
})
function source(s: string | undefined): string {
  switch (s) {
    case 'extension':
      return t('extension', '扩展')
    case 'prompt':
      return t('prompt', '提示词')
    case 'skill':
      return t('skill', '技能')
    default:
      return s ?? ''
  }
}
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
            <code class="w-40 shrink-0 truncate font-mono text-[12.5px] text-accent">/{{ c.name }}<span v-if="c.args" class="text-dim"> {{ c.args }}</span></code>
            <span class="min-w-0 text-muted">{{ c.description() }}</span>
          </li>
        </ul>
        <p class="mt-2 text-[12px] text-dim">{{ t('Any other text starting with / is sent to Pi as a prompt.', '其他以 / 开头的文本会作为提示词发给 Pi。') }}</p>
      </section>

      <section v-if="piState !== 'none'">
        <h3 class="mb-2 text-xs font-semibold tracking-wider text-dim uppercase">{{ t("This session's Pi commands", '本会话的 Pi 命令') }}</h3>
        <p v-if="piState === 'loading'" class="flex items-center gap-2 text-muted"><Spinner /> {{ t('Loading…', '正在加载…') }}</p>
        <p v-else-if="piState === 'failed'" class="text-muted">{{ t('Pi commands are unavailable', '无法获取 Pi 命令') }}</p>
        <p v-else-if="!pi.length" class="text-muted">{{ t('None', '无') }}</p>
        <ul v-else class="space-y-1.5">
          <li v-for="c in pi" :key="c.name" class="flex items-start gap-3">
            <code class="w-40 shrink-0 truncate font-mono text-[12.5px]">/{{ c.name }}</code>
            <span class="min-w-0 flex-1 text-muted">{{ c.description }}</span>
            <span v-if="c.source" class="shrink-0 text-[11px] text-dim">{{ source(c.source) }}</span>
          </li>
        </ul>
      </section>
    </div>
  </Modal>
</template>
