<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { Methods, type ModelsPreviewResult } from '@/protocol/types'
import { call, isOpen } from '@/stores/connection'
import { getTab, sessionAction, tabMeta } from '@/stores/sessions'
import { t } from '@/lib/i18n'
import { ListBox, Modal } from '@/ui'
import { handoffChoices, requestHandoff, type HandoffChoice } from './handoff'

/** /handoff: pick another ready backend to prepare an independent sanitized draft. */
const props = defineProps<{ tabId: string; session: string; actionKey: string }>()
const emit = defineEmits<{ close: [] }>()
const filter = ref('')
const list = ref<{ onKey: (e: KeyboardEvent) => boolean } | null>(null)
const catalog = ref<ModelsPreviewResult | null>(null)
const status = ref<'loading' | 'ready' | 'failed' | 'offline'>('loading')

const tab = computed(() => {
  const current = getTab(props.tabId)
  return current && sessionAction(current, 'handoff')?.key === props.actionKey ? current : undefined
})
watch(tab, cur => { if (!cur) emit('close') }, { immediate: true })

onMounted(async () => {
  const cur = tab.value
  if (!cur) return
  if (!isOpen()) {
    status.value = 'offline'
    return
  }
  try {
    const res = await call(Methods.ModelsPreview, { cwd: cur.cwd })
    if (!tab.value) return
    catalog.value = res
    status.value = 'ready'
  } catch {
    if (!tab.value) return
    status.value = 'failed'
  }
})

const source = computed(() => tabMeta(tab.value)?.source ?? '')
const all = computed(() => handoffChoices(catalog.value?.routes ?? [], source.value))
const choices = computed(() => {
  const q = filter.value.trim().toLowerCase()
  return q
    ? all.value.filter(c => c.label.toLowerCase().includes(q) || c.detail.toLowerCase().includes(q) || c.backendId.toLowerCase().includes(q))
    : all.value
})
const emptyText = computed(() => {
  if (status.value === 'loading') return t('Loading backends…', '正在加载可用后端…')
  if (status.value === 'offline') return t('Daemon disconnected', 'daemon 已断开')
  if (status.value === 'failed') return t('Could not load available backends', '无法加载可用后端')
  if (filter.value.trim()) return t('No matching backend', '没有匹配的后端')
  return t('No other ready backend available', '没有其他就绪的目标后端')
})

function choose(c: HandoffChoice) {
  const cur = tab.value
  emit('close')
  if (cur && cur.session === props.session) void requestHandoff(cur, c.backendId, catalog.value)
}
function onKey(e: KeyboardEvent) {
  list.value?.onKey(e)
}
</script>

<template>
  <Modal :title="t('Handoff to another backend', '交接到其他后端')" width="32rem" @close="emit('close')">
    <input
      v-model="filter"
      autofocus
      class="mb-2 w-full rounded-control border border-line bg-surface px-3 py-2 text-control outline-none focus:border-accent"
      :placeholder="t('Filter backends…', '筛选后端…')"
      data-testid="handoff-filter"
      @keydown="onKey"
    />
    <ListBox ref="list" :items="choices" max-height="18rem" :empty="emptyText" data-testid="handoff-list" @choose="choose" @cancel="emit('close')">
      <template #default="{ item }">
        <div class="min-w-0" data-testid="handoff-choice" :data-backend="item.backendId">
          <div class="truncate font-medium">{{ item.label }}</div>
          <div v-if="item.detail" class="truncate text-meta text-muted">{{ item.detail }}</div>
        </div>
      </template>
    </ListBox>
    <template #footer>
      <span class="mr-auto text-meta text-dim">{{ t('Enter prepare handoff draft · Esc close', 'Enter 准备交接草稿 · Esc 关闭') }}</span>
    </template>
  </Modal>
</template>
