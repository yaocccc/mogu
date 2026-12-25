<script setup lang="ts">
import { computed } from 'vue'
import { findCommand, runCommand } from '@/ext'
import { savedLive } from '@/features/sidebar/history'
import { activeTab, closeSession, isDraft, startDraft, resubscribe, sessionAction, sessions } from '@/stores/sessions'
import { liveByLogicalId } from '@/stores/daemon'
import { copy } from '@/stores/ui'
import { inWorkspace } from '@/stores/daemons'
import { narrow } from '@/lib/media'
import { connection } from '@/stores/connection'
import { openDaemonPanel } from '@/stores/daemons'
import { t } from '@/lib/i18n'
import { ActionMenu, type MenuEntry } from '@/ui'

/**
 * The title opens actions on the viewed session that exist
 * elsewhere. Commands run through the command registry (/name, /fork,
 * /archive, /delete), so a feature that is not installed simply has no entry.
 * The daemon switcher stays available even with the sidebar hidden.
 */
const entries = computed<MenuEntry[]>(() => {
  const tab = activeTab.value
  const out: MenuEntry[] = []
  if (narrow.value) out.push({ id: 'new', label: t('New session', '新会话'), icon: 'plus', run: () => inWorkspace(startDraft) })
  out.push({ id: 'daemon', label: t('Switch daemon…', '切换服务…'), icon: 'plug', run: openDaemonPanel })
  if (narrow.value && tab?.phase === 'sync-failed' && connection.state === 'open') {
    out.push({ id: 'retry', label: t('Retry sync', '重新同步'), icon: 'history', run: () => resubscribe(tab) })
  }
  if (!tab) return out
  const logicalId = tab.logicalId
  const info = (logicalId && liveByLogicalId(logicalId)) || tab.snapshot?.meta
  const file = tab.file || tab.snapshot?.meta?.file || ''
  const saved = !isDraft(tab) && !!(file || tab.logicalId)
  const cmd = (name: string) => {
    const spec = findCommand(name)
    return !!spec && (!spec.available || spec.available({ tab, args: '' }))
  }
  if (saved && cmd('name')) out.push({ id: 'rename', label: t('Rename…', '重命名…'), icon: 'edit', run: () => runCommand('/name', tab) })
  const fork = sessionAction(tab, 'fork')
  if (fork && cmd('fork')) out.push({ id: 'fork', label: t('Fork from a turn…', '从某一轮分叉…'), icon: 'fork', run: () => {
    if (activeTab.value === tab && sessionAction(tab, 'fork')?.key === fork.key) runCommand('/fork', tab)
  } })
  const handoff = sessionAction(tab, 'handoff')
  if (handoff && cmd('handoff')) out.push({ id: 'handoff', label: t('Handoff to backend…', '交接到其他后端…'), icon: 'external', run: () => {
    if (activeTab.value === tab && sessionAction(tab, 'handoff')?.key === handoff.key) runCommand('/handoff', tab)
  } })
  if (tab.cwd) out.push({ id: 'copy-cwd', label: t('Copy directory', '复制工作目录'), icon: 'folder', run: () => copy(tab.cwd, t('directory', '工作目录')) })
  if (file) out.push({ id: 'copy-file', label: t('Copy session file path', '复制会话文件路径'), icon: 'copy', run: () => copy(file, t('session file path', '会话文件路径')) })
  else if (saved && logicalId && info && savedLive(info)) out.push({ id: 'copy-id', label: t('Copy session ID', '复制会话 ID'), icon: 'copy', run: () => copy(logicalId, t('session ID', '会话 ID')) })
  if (sessions.active.includes(tab.id) && !isDraft(tab)) out.push({ id: 'close', label: t('Close', '关闭'), icon: 'x', run: () => closeSession(tab.id) })
  if (saved && cmd('archive')) out.push({ id: 'archive', divider: !narrow.value, label: t('Archive…', '归档…'), icon: 'archive', run: () => runCommand('/archive', tab) })
  const canDelete = file || (tab.logicalId && (info?.nativeDelete || info?.deleteAll))
  if (saved && canDelete && cmd('delete')) out.push({ id: 'delete', danger: !narrow.value, label: t('Delete…', '删除…'), icon: 'trash', run: () => runCommand('/delete', tab) })
  return out
})
</script>

<template>
  <ActionMenu header :entries="entries" :label="t('Session actions', '会话操作')" testid="header-menu">
    <template #icon><slot /></template>
  </ActionMenu>
</template>
