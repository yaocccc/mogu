import { computed, reactive, ref, shallowRef, watch } from 'vue'
import { t } from '@/lib/i18n'
import { toast } from '@/stores/ui'
import { hosts, markTask, tasks, type Task } from './tasks'

// Preserve navigation, but not conversation contents, across a full-session visit.
export const board = reactive({
  query: '', host: null as string | null, group: 'status' as 'status' | 'host' | 'project',
  folded: new Set<string>(), selected: '', scroll: 0,
})

interface Group {
  key: string
  title: string
  status?: Task['kind']
  rows: Task[]
}

export function useBoard() {
  const statuses = computed(() => ({
    waiting: t('Pending', '待处理'), error: t('Failed', '异常'),
    unread: t('To review', '待查看'), working: t('In progress', '进行中'),
  }))
  const groups = computed(() => {
    const term = board.query.trim().toLowerCase()
    const result = new Map<string, Group>()
    for (const task of tasks.value) {
      if (board.host !== null && task.hostId !== board.host) continue
      if (term && ![task.title, task.project, task.cwd, task.host, task.backend, task.summary]
        .some(value => value?.toLowerCase().includes(term))) continue
      const status = board.group === 'status' ? task.kind : undefined
      const title = status ? statuses.value[status] : board.group === 'host' ? task.host
        : task.projectLabel || t('No project', '无项目')
      const key = board.group === 'project' ? JSON.stringify([task.hostId, task.projectCwd || task.cwd])
        : board.group + ':' + (status ?? task.hostId)
      let group = result.get(key)
      if (!group) {
        group = { key, title, status, rows: [] }
        result.set(key, group)
      }
      group.rows.push(task)
    }
    return [...result.values()]
  })
  const visible = computed(() => groups.value.flatMap(g => board.folded.has(g.key) ? [] : g.rows))
  const marking = ref(false)
  // A mark can retire the selected row before the RPC returns. Keep that
  // one preview attached for undo, unless a newer task supersedes it.
  const retained = shallowRef<{ row: Task; source?: string }>()
  const current = computed(() => {
    const active = visible.value.find(row => row.key === board.selected)
    const pin = retained.value
    const latest = pin && tasks.value.find(task => task.key === pin.row.key)
    if (pin && pin.row.key === board.selected && (!latest || latest.version === pin.source)) {
      const host = hosts.value.find(h => h.id === pin.row.hostId)
      if (host) return { ...pin.row, offline: host.offline }
    }
    return active ?? visible.value[0]
  })
  watch(current, task => {
    if (task) board.selected = task.key
    const pin = retained.value
    if (pin && (task?.key !== pin.row.key || task.version !== pin.row.version)) retained.value = undefined
  }, { immediate: true })
  watch(hosts, list => {
    if (board.host !== null && !list.some(host => host.id === board.host)) board.host = null
  }, { immediate: true })
  watch(() => [board.query, board.host, board.group], () => { retained.value = undefined })

  function select(row: Task) {
    retained.value = undefined
    board.selected = row.key
  }
  function toggle(key: string) {
    retained.value = undefined
    if (!board.folded.delete(key)) board.folded.add(key)
  }
  const nextTask = computed(() => {
    const list = visible.value
    const index = list.findIndex(task => task.key === board.selected)
    for (let offset = 1; offset <= list.length; offset++) {
      const task = list[(index + offset) % list.length]
      if (task.key !== board.selected && !task.offline && task.kind !== 'working') return task
    }
  })
  async function toggleRead() {
    const task = current.value
    if (!task || task.offline || marking.value) return
    const pin = { row: task, source: task.version }
    retained.value = pin
    marking.value = true
    try {
      const updated = await markTask(task, !task.read)
      if (retained.value === pin) retained.value = updated.read ? { ...pin, row: updated } : undefined
    } catch {
      if (retained.value === pin) retained.value = undefined
      toast('warning', t('Could not update read status. Check the latest result.', '未能更新已读状态，请查看最新结果。'))
    } finally {
      marking.value = false
    }
  }
  return { groups, statuses, current, nextTask, marking, select, toggle, toggleRead }
}
