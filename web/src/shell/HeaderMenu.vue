<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { findCommand, runCommand } from '@/ext'
import { activeTab, closeSession, isDraft, sessions, tabMeta } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { Icon, Popover } from '@/ui'

/**
 * The top bar's ⋯ menu: actions on the viewed session that already exist
 * elsewhere. Commands run through the command registry (/name, /fork,
 * /delete), so a feature that is not installed simply has no entry; none
 * is red. A draft (New session) has only "Copy directory".
 */
interface Entry {
  id: string
  label: string
  icon: string
  run: () => void
}

const open = ref(false)
const button = ref<HTMLElement | null>(null)
const pop = ref<{ panel: HTMLElement | null } | null>(null)

async function copy(text: string, what: string) {
  const ok = await copyText(text)
  toast(ok ? 'success' : 'error', ok ? t('Copied ', '已复制') + what : t('Copy failed', '复制失败'), { ms: 1500 })
}

const entries = computed<Entry[]>(() => {
  const tab = activeTab.value
  if (!tab) return []
  const file = tab.file || tabMeta(tab)?.file || ''
  const saved = !isDraft(tab) && !!(file || tab.logicalId)
  const cmd = (name: string) => {
    const spec = findCommand(name)
    return !!spec && (!spec.available || spec.available({ tab, args: '' }))
  }
  const out: Entry[] = []
  if (saved && cmd('name')) out.push({ id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => runCommand('/name', tab) })
  if (file && !tab.snapshot?.items.some(i => i.segmentId) && cmd('fork')) out.push({ id: 'fork', label: t('Fork from a turn…', '从某一轮分叉…'), icon: 'fork', run: () => runCommand('/fork', tab) })
  if (tab.cwd) out.push({ id: 'copy-cwd', label: t('Copy directory', '复制工作目录'), icon: 'folder', run: () => copy(tab.cwd, t('directory', '工作目录')) })
  if (file) out.push({ id: 'copy-file', label: t('Copy session file path', '复制会话文件路径'), icon: 'copy', run: () => copy(file, t('session file path', '会话文件路径')) })
  if (sessions.active.includes(tab.id) && !isDraft(tab)) out.push({ id: 'close', label: t('Close', '关闭'), icon: 'x', run: () => closeSession(tab.id) })
  if (saved && cmd('delete')) out.push({ id: 'delete', label: file ? t('Delete…', '删除…') : t('Hide…', '隐藏…'), icon: 'trash', run: () => runCommand('/delete', tab) })
  return out
})

const items = () => [...(pop.value?.panel?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])]

watch(open, async (v) => {
  if (!v) return
  await nextTick()
  items()[0]?.focus()
})

function close(refocus = false) {
  open.value = false
  if (refocus) button.value?.focus()
}

function run(e: Entry) {
  close()
  e.run()
}

function onKey(e: KeyboardEvent) {
  const list = items()
  const i = list.indexOf(document.activeElement as HTMLElement)
  if (e.key === 'ArrowDown') list[(i + 1) % list.length]?.focus()
  else if (e.key === 'ArrowUp') list[(i - 1 + list.length) % list.length]?.focus()
  else if (e.key === 'Escape') close(true)
  else return
  e.preventDefault()
  e.stopPropagation()
}
</script>

<template>
  <Popover v-if="entries.length" ref="pop" v-model:open="open" align="end" :escape="false" panel-class="min-w-[12rem] py-1">
    <template #trigger>
      <button
        ref="button"
        class="flex h-7 w-7 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-fg"
        :class="open && 'bg-hover text-fg'"
        :title="t('Session actions', '会话操作')"
        :aria-label="t('Session actions', '会话操作')"
        aria-haspopup="menu"
        :aria-expanded="open"
        data-testid="header-menu"
        @click.stop="open = !open"
      >
        <Icon name="dots" :size="16" />
      </button>
    </template>
    <div role="menu" @keydown="onKey">
      <button
        v-for="e in entries"
        :key="e.id"
        role="menuitem"
        class="flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-ui text-fg outline-none hover:bg-hover focus:bg-hover"
        :data-testid="'header-menu-' + e.id"
        @click.stop="run(e)"
      >
        <Icon :name="e.icon" :size="14" class="shrink-0 text-muted" />
        {{ e.label }}
      </button>
    </div>
  </Popover>
</template>
