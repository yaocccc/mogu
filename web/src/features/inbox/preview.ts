import { computed, ref, shallowRef, watch } from 'vue'
import { oneLine } from '@/lib/format'
import { t } from '@/lib/i18n'
import { applyPatch, normalizeSnapshot } from '@/protocol/apply'
import { errorMessage } from '@/protocol/errors'
import { Events, Methods, type OperationStatus, type Patch, type Snapshot } from '@/protocol/types'
import { activeHosts } from '@/stores/active'
import { call, connection, isOpen, newClient, onEvent } from '@/stores/connection'
import { daemon, sameDaemonInstance } from '@/stores/daemon'
import { chatId, credentialOf, profileById } from '@/stores/daemons'
import { readWindow } from '@/stores/sessionHistory'
import { HISTORY_BYTES, snapshotPatch, tabByLogicalId, tabBySession } from '@/stores/sessions'
import type { Task } from './tasks'

let nextChannel = 0

export interface PreviewChannel {
  id: number
  call: typeof call
  meta: () => Snapshot['meta'] | undefined
  current: () => boolean
  scope: string
  occurrence: string
  skew: number
  onOperation: (fn: (op: OperationStatus) => void) => () => void
}

export function usePreview(task: () => Task) {
  const local = computed(() => task().hostId === chatId())
  const profile = computed(() => profileById(task().hostId))
  const feed = computed(() => activeHosts.get(task().hostId))
  const info = computed(() => local.value ? daemon.info : feed.value?.list?.info)
  const shared = computed(() => {
    const { session, logicalId } = task()
    if (!local.value) return
    const tab = logicalId ? tabByLogicalId(logicalId) : tabBySession(session || '')
    if (tab?.phase === 'opening' || (tab?.phase === 'subscribing' && (!session || tab.session === session))) return 'loading'
    if (tab?.phase === 'ready' && tab.snapshot?.meta && (!session || tab.session === session) &&
        !tab.snapshot.meta.hidden && (!logicalId || tab.snapshot.meta.logicalId === logicalId)) return tab
  })
  const offline = computed(() => task().offline || (local.value ? !isOpen() : feed.value?.status !== 'online'))
  const channel = shallowRef<PreviewChannel>()
  const snapshot = shallowRef<Snapshot>()
  const deferred = ref(-1)
  function display(snap: Snapshot, patch?: Patch) {
    snapshot.value = snap
    // Text/thinking deltas never change placeholders. Only a different
    // window or a structural replacement can invalidate this position.
    if (patch && !patch.items) return
    let i = snap.items.length - 1
    while (i >= 0 && !snap.items[i].deferredBytes) i--
    deferred.value = i
  }
  const error = ref('')
  const reading = ref(false)
  const historyError = ref('')
  const retry = ref(0)
  const reload = () => { retry.value++ }

  // The daemon owns one subscription window per peer and handle. Reuse the
  // local tab by reference, or open a private peer for this selection only.
  watch([
    () => task().key, () => task().session, local, shared, offline, () => profile.value?.url,
    () => info.value?.startedAt, () => info.value?.pid, () => local.value && connection.generation, retry,
  ], (_values, _previous, cleanup) => {
    snapshot.value = channel.value = undefined
    error.value = historyError.value = ''
    reading.value = false
    const { logicalId, session, hostId, key } = task()
    const owner = info.value
    if (offline.value || !owner) return
    const url = local.value ? connection.url : profile.value?.url
    const scope = JSON.stringify([hostId, url, logicalId || [owner.startedAt, session]])
    const occurrence = JSON.stringify([scope, owner.pid, owner.startedAt])
    const tab = shared.value
    if (tab === 'loading') return
    const meta = () => snapshot.value?.meta
    let active = true
    const current = () => active && !offline.value && key === task().key && sameDaemonInstance(owner, info.value)
    cleanup(() => { active = false })
    if (tab) {
      channel.value = {
        id: ++nextChannel, call, scope, occurrence, current, meta, skew: daemon.skew, onOperation: fn => onEvent(Events.SessionOperationChanged, fn),
      }
      cleanup(watch(() => tab.snapshot, (snap, previous) => {
        if (!snap || !current()) return
        const old = snapshot.value
        const patch = previous ? snapshotPatch(snap) : undefined
        // Normally the two panes share the same immutable snapshot. Replay
        // patches only after this pane has loaded its own pages or chunks.
        if (patch && old && old !== previous) {
          const next = applyPatch(old, patch)
          if (next.ok) return display(next.snapshot, patch)
        }
        display(snap, patch)
      }, { immediate: true, flush: 'sync' }))
      return
    }
    const credential = credentialOf(hostId)
    const changed = t('Session changed. Refresh the preview.', '会话已变化，请刷新预览。')
    if (!url || profile.value?.url !== url || !credential || (!local.value && feed.value?.url !== url)) {
      error.value = t('Cannot connect to this host.', '无法连接到该主机。')
      return
    }
    const peer = newClient(url, credential)
    let writes = 0
    cleanup(() => {
      // Navigation releases the full subscription immediately, but keep
      // the RPC transport until its outstanding action replies or times out.
      if (!writes || (hostId === task().hostId && task().offline)) peer.close()
      else if (handle) void peer.call(Methods.SessionUnsubscribe, { session: handle }).catch(() => {})
    })
    const online = () => current() && peer.state === 'open'
    const valid = () => online() && credentialOf(hostId) === credential
    const rpc = peer.call.bind(peer) as typeof call
    const link: PreviewChannel = {
      id: ++nextChannel, scope, occurrence, current: valid, meta,
      call(method, ...args) {
        const request = rpc(method, ...args)
        if (method !== Methods.SessionDialog && method !== Methods.SessionSubmit) return request
        writes++
        return request.finally(() => {
          if (--writes === 0 && !active) peer.close()
        })
      },
      skew: local.value ? daemon.skew : feed.value?.list?.skew ?? 0,
      onOperation: fn => peer.on(Events.SessionOperationChanged, fn),
    }
    function fail(reason: string) {
      if (!current()) return
      active = false
      channel.value = undefined
      error.value = reason
      peer.close()
    }
    let handle = session
    let buffer: Patch[] | undefined
    function matches(snap: Snapshot) {
      return snap.meta?.session === handle && (!logicalId || snap.meta.logicalId === logicalId) && !snap.meta.hidden
    }
    async function subscribe() {
      if (!handle || !valid() || buffer) return
      channel.value = undefined
      reading.value = false
      buffer = []
      try {
        let snap = normalizeSnapshot(await rpc(Methods.SessionSubscribe, {
          session: handle, maxBytes: HISTORY_BYTES, lazyToolDetails: true, toolDisplay: true,
        }))
        if (!valid()) return
        for (const patch of buffer) {
          if (patch.revision <= snap.revision) continue
          const result = applyPatch(snap, patch)
          if (!result.ok) return fail(changed)
          snap = result.snapshot
        }
        if (!matches(snap)) return fail(changed)
        display(snap)
        channel.value = link
      } catch (e) {
        fail(oneLine(errorMessage(e)))
      } finally {
        buffer = undefined
      }
    }
    peer.on(Events.SessionPatch, p => {
      if (!online() || p.session !== handle) return
      if (buffer) {
        if (buffer.length >= 128) return fail(changed)
        buffer.push(p)
      } else if (snapshot.value) {
        const next = applyPatch(snapshot.value, p)
        if (next.ok && matches(next.snapshot)) display(next.snapshot, p)
        else void subscribe()
      }
    })
    peer.on(Events.SessionClosed, data => {
      if (data.session === handle) fail(changed)
    })
    peer.onState(state => {
      if (state === 'reconnecting') fail(t('Connection lost.', '连接已断开。'))
    })
    void peer.connect().then(async greeting => {
      if (!valid()) return
      if (!sameDaemonInstance(owner, greeting)) return fail(changed)
      if (!handle && logicalId) {
        const opened = await rpc(Methods.SessionOpen, { logicalId })
        if (!valid()) return
        if (opened.session.logicalId !== logicalId) return fail(changed)
        handle = opened.session.session
      }
      if (!handle) return fail(changed)
      await subscribe()
    }).catch(e => fail(oneLine(errorMessage(e))))
  }, { immediate: true, flush: 'sync' })

  async function more(index?: number) {
    const snap = snapshot.value
    const link = channel.value
    if (!snap || !link?.current() || reading.value) return
    reading.value = true
    historyError.value = ''
    const current = () => link === channel.value && link.current() && snapshot.value === snap
    try {
      const data = await readWindow(snap.meta.session, snap, index, current, link.call)
      if (data && current()) display(data)
    } catch (e) {
      if (current()) historyError.value = oneLine(errorMessage(e))
    } finally {
      if (link === channel.value) reading.value = false
    }
  }
  return { channel, snapshot, deferred, offline, error, reload, more, reading, historyError }
}
