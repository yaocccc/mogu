<script setup lang="ts">
import { computed } from 'vue'
import { findCommand, runCommand } from '@/ext'
import { activeTab, closeSession, isDraft, sessions, tabMeta } from '@/stores/sessions'
import { toast } from '@/stores/ui'
import { copyText } from '@/lib/clipboard'
import { t } from '@/lib/i18n'
import { ActionMenu, type MenuEntry } from '@/ui'

/**
 * The top bar's ⋯ menu: actions on the viewed session that already exist
 * elsewhere. Commands run through the command registry (/name, /fork,
 * /delete), so a feature that is not installed simply has no entry; none
 * is red. A draft (New session) has only "Copy directory".
 */
async function copy(text: string, what: string) {
  const ok = await copyText(text)
  toast(ok ? 'success' : 'error', ok ? t('Copied ', '已复制') + what : t('Copy failed', '复制失败'), { ms: 1500 })
}

const entries = computed<MenuEntry[]>(() => {
  const tab = activeTab.value
  if (!tab) return []
  const file = tab.file || tabMeta(tab)?.file || ''
  const saved = !isDraft(tab) && !!(file || tab.logicalId)
  const cmd = (name: string) => {
    const spec = findCommand(name)
    return !!spec && (!spec.available || spec.available({ tab, args: '' }))
  }
  const out: MenuEntry[] = []
  if (saved && cmd('name')) out.push({ id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => runCommand('/name', tab) })
  if (file && !tab.snapshot?.items.some(i => i.segmentId) && cmd('fork')) out.push({ id: 'fork', label: t('Fork from a turn…', '从某一轮分叉…'), icon: 'fork', run: () => runCommand('/fork', tab) })
  if (tab.cwd) out.push({ id: 'copy-cwd', label: t('Copy directory', '复制工作目录'), icon: 'folder', run: () => copy(tab.cwd, t('directory', '工作目录')) })
  if (file) out.push({ id: 'copy-file', label: t('Copy session file path', '复制会话文件路径'), icon: 'copy', run: () => copy(file, t('session file path', '会话文件路径')) })
  if (sessions.active.includes(tab.id) && !isDraft(tab)) out.push({ id: 'close', label: t('Close', '关闭'), icon: 'x', run: () => closeSession(tab.id) })
  if (saved && cmd('delete')) out.push({ id: 'delete', label: file ? t('Delete…', '删除…') : t('Hide…', '隐藏…'), icon: 'trash', run: () => runCommand('/delete', tab) })
  return out
})
</script>

<template>
  <ActionMenu header :entries="entries" :label="t('Session actions', '会话操作')" testid="header-menu" />
</template>
