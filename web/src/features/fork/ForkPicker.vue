<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { getTab, sessionAction } from '@/stores/sessions'
import { oneLine, truncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { ListBox, Modal } from '@/ui'
import { forkChoices, requestFork, type ForkChoice } from './fork'

/** /fork: the session's turns, newest first; choosing one forks it into a new tab. */
const props = defineProps<{ tabId: string; session: string; actionKey: string }>()
const emit = defineEmits<{ close: [] }>()
const filter = ref('')
const list = ref<{ onKey: (e: KeyboardEvent) => boolean } | null>(null)
const tab = computed(() => {
  const current = getTab(props.tabId)
  return current && sessionAction(current, 'fork')?.key === props.actionKey ? current : undefined
})
watch(tab, cur => { if (!cur) emit('close') }, { immediate: true })
const all = computed(() => forkChoices(tab.value?.snapshot?.items ?? []))
const choices = computed(() => {
  const q = filter.value.trim().toLowerCase()
  return q ? all.value.filter((c) => c.text.toLowerCase().includes(q) || c.reply.toLowerCase().includes(q)) : all.value
})

function choose(c: ForkChoice) {
  const cur = tab.value
  emit('close')
  // The session may have been released or re-bound while the list was open.
  if (cur && cur.session === props.session) void requestFork(cur, c.id)
}
function onKey(e: KeyboardEvent) {
  list.value?.onKey(e)
}
</script>

<template>
  <Modal :title="t('Fork from a turn', '从某一轮分叉')" width="36rem" @close="emit('close')">
    <input
      v-model="filter"
      autofocus
      class="mb-2 w-full rounded-control border border-line bg-surface px-3 py-2 text-control outline-none focus:border-accent"
      :placeholder="t('Filter turns…', '筛选轮次…')"
      data-testid="fork-filter"
      @keydown="onKey"
    />
    <ListBox ref="list" :items="choices" max-height="22rem" :empty="t('No matching turn', '没有匹配的轮次')" data-testid="fork-list" @choose="choose" @cancel="emit('close')">
      <template #default="{ item }">
        <div class="min-w-0" data-testid="fork-choice">
          <div class="truncate">
            <span class="mr-1.5 text-meta text-dim">{{ t('Turn ' + item.turn, '第 ' + item.turn + ' 轮') }}</span>{{ oneLine(item.text) || t('(no text)', '（无文本）') }}
          </div>
          <div class="truncate text-meta text-muted">{{ item.reply ? t('Reply: ', '回复：') + truncate(oneLine(item.reply), 160) : t('Reply: (no text)', '回复：（无文本）') }}</div>
        </div>
      </template>
    </ListBox>
    <template #footer>
      <span class="mr-auto text-meta text-dim">{{ t('Enter fork and view the new session · Esc close', 'Enter 分叉并查看新会话 · Esc 关闭') }}</span>
    </template>
  </Modal>
</template>
