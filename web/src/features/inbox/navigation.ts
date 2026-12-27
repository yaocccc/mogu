import { computed, reactive } from 'vue'
import { t } from '@/lib/i18n'
import { cancelChatSwitch } from '@/stores/daemons'
import { onInbox } from '@/stores/sessions'
import { closeInspector } from '@/stores/ui'
import { attentionCount } from './tasks'

export { onInbox }
export const inboxTitle = computed(() => t('Inbox', '收件箱'))
export const filters = reactive({ query: '', host: null as string | null, selected: '', scroll: 0 })

// Browsing is local, even when the workspace behind a guest chat is offline.
export const inboxEntry = computed(() => ({
  id: 'open-inbox', icon: 'inbox', title: inboxTitle.value, selected: onInbox.value,
  count: attentionCount.value, hint: t('Pending, failed or awaiting review', '待处理、异常或待查看'),
  run() {
    cancelChatSwitch()
    closeInspector()
    onInbox.value = true
  },
}))
