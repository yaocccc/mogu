import { computed, ref, watch } from 'vue'
import { t } from '@/lib/i18n'
import { onHome, showHome } from '@/stores/sessions'
import { attentionCount } from './tasks'

export const onInbox = ref(false)
export const inboxTitle = computed(() => t('Inbox', '收件箱'))

// Share Home's no-session view, without changing the selected project or draft.
export const inboxEntry = computed(() => ({
  id: 'open-inbox', icon: 'inbox', title: inboxTitle.value, selected: onInbox.value,
  count: attentionCount.value, hint: t('Waiting for you or unread', '待回复或未读'),
  run() {
    showHome()
    onInbox.value = true
  },
}))

export function showDashboard() {
  onInbox.value = false
  showHome()
}

// Closing a conversation should still return to the dashboard.
watch(onHome, home => {
  if (!home) onInbox.value = false
}, { flush: 'sync' })
