import { findCommand } from '@/ext'
import { ui } from '@/stores/ui'
import { t } from '@/lib/i18n'

/**
 * Keys of the web client. Browsers reserve many of the terminal client's
 * Ctrl shortcuts (Ctrl+N, Ctrl+T …), so the web client uses the composer
 * keys below plus slash commands; this list only names keys the web client
 * handles.
 */
export interface KeyHint {
  keys: string[]
  label: () => string
}

export const KEY_HINTS: KeyHint[] = [
  { keys: ['Enter'], label: () => ui.enterNewline ? t('New line', '换行') : t('Send the message', '发送消息') },
  { keys: ['Shift+Enter', 'Ctrl+J'], label: () => t('New line', '换行') },
  { keys: ['/'], label: () => t('Commands (type at the start of the input)', '命令（在输入开头键入）') },
  { keys: ['↑', '↓'], label: () => t('Recall sent messages from an empty input (↑ older, ↓ newer)', '输入为空时，按 ↑ 回溯已发送消息，按 ↓ 逐条返回') },
  { keys: ['↑', '↓'], label: () => t('Move in completions and lists', '在补全和列表中移动') },
  { keys: ['Tab', 'Enter'], label: () => t('Accept a completion', '接受补全') },
  { keys: ['Ctrl+L'], label: () => t('Model panel (also /model): ↑↓ move to models, thinking and Fastmode · ←→ switch group in the list, adjust on a setting row · Tab group · Space apply · Enter apply and close', '模型面板（也可用 /model）：↑↓ 在模型、思考档位与 Fastmode 间移动 · ←→ 在列表中切换分组、在设置行调整 · Tab 切换分组 · Space 应用 · Enter 应用并关闭') },
  { keys: ['Esc'], label: () => t('Close a dialog, the details pane or the sidebar drawer', '关闭对话框、详情面板或侧栏抽屉') },
]

/** A short list for the dashboard card: keys and the commands that exist. */
export function dashboardShortcuts(): { key: string; label: string }[] {
  const out = [
    { key: 'Enter', label: ui.enterNewline ? t('New line', '换行') : t('Send', '发送') },
    { key: 'Shift+Enter', label: t('New line', '换行') },
  ]
  for (const [name, label] of [
    ['model', t('Select model', '选择模型')],
    ['resume', t('Resume session', '恢复会话')],
    ['setting', t('Settings', '设置')],
  ] as const) {
    if (findCommand(name)) out.push({ key: '/' + name, label })
  }
  out.push({ key: '/help', label: t('All shortcuts and commands', '全部快捷键与命令') })
  return out
}
