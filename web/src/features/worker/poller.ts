import { reactive } from 'vue'
import { Codes, WorkerTranscriptReasons as R, type WorkerTranscript, type WorkerTranscriptParams } from '@/protocol/types'
import { LocalCodes, errorCode, isMoguError } from '@/protocol/errors'
import { messages, t } from '@/lib/i18n'

/**
 * Reads one Worker task's own conversation (session.workerTranscript), like
 * the terminal client's worker_page.go: it asks again about every half
 * second with the last revision while the recording may grow, keeps the
 * items when nothing changed, and stops when the task ended. A reply only
 * applies while its request is the newest one of a running poller, so
 * replies that arrive after a stop, a restart or a newer request drop.
 *
 * When the recording cannot be read at all the page falls back to the
 * task's brief details; when content was already shown it is kept and
 * marked incomplete. The session itself is never treated as lost.
 */

export const POLL_MS = 500

/** Fallback reasons besides the protocol's WorkerTranscriptReasons. */
export const OLD_DAEMON = 'old_daemon'
/** The daemon does not know this task's recording (not_found). */
export const NOT_LISTED = 'not_found'
/** A Worker task inside a Worker recording. */
export const NESTED = 'nested'
/** The page's connection or binding is gone; a new page must read again. */
export const STALE = 'stale_page'

/** Full replies replace the recording. Omitted fields reset to the same
 * defaults as a recording which has not yet arrived. */
function recording(v?: WorkerTranscript) {
  return {
    revision: v?.revision ?? 0,
    items: v?.items ?? [],
    omitted: v?.omitted ?? 0,
    model: v?.model ?? '',
    busy: !!v?.busy,
    ended: !!v?.ended,
    status: v?.status ?? '',
    incomplete: !!v?.incomplete,
    reason: v?.reason ?? '',
    error: v?.error ?? '',
  }
}

export interface PollState extends ReturnType<typeof recording> {
  /** Pinned from the descriptor or the first identified legacy reply. */
  id: string
  /** A first reply arrived. */
  loaded: boolean
  /** Non-empty: no recording can be shown, why (a reason code). */
  fallback: string
  /** A read failed after content was shown; nothing more is read. */
  failed: boolean
  /** The poller is paused (tab hidden, offline) or stopped. */
  paused: boolean
}

export interface PollerOptions {
  session: string
  id?: string
  toolId: string
  task: number
  call: (params: WorkerTranscriptParams) => Promise<WorkerTranscript>
  every?: number
  schedule?: (fn: () => void, ms: number) => () => void
}

function defaultSchedule(fn: () => void, ms: number): () => void {
  const id = setTimeout(fn, ms)
  return () => clearTimeout(id)
}

export class TranscriptPoller {
  readonly state: PollState = reactive({
    id: '',
    loaded: false,
    ...recording(),
    fallback: '',
    failed: false,
    paused: true,
  })
  private token = 0
  private pending = false
  private running = false
  private cancelTimer: (() => void) | null = null
  private readonly opts: Required<PollerOptions>

  constructor(opts: PollerOptions) {
    this.opts = { id: '', every: POLL_MS, schedule: defaultSchedule, ...opts }
    this.state.id = this.opts.id
  }

  /** Nothing more will be read. */
  get done(): boolean {
    const s = this.state
    return s.ended || s.fallback !== '' || s.failed
  }

  /** fail shows the brief page at once (nothing to read). */
  fallBack(reason: string): void {
    this.state.fallback = reason
    this.stop()
  }

  /**
   * retire ends this poller for good: content already shown stays, marked
   * incomplete; otherwise the page falls back to the brief details.
   */
  retire(reason: string): void {
    if (this.done) return
    const s = this.state
    if (s.loaded && s.items.length) {
      s.failed = true
      s.incomplete = true
      s.reason = reason
      s.error = ''
      s.busy = false
    } else s.fallback = reason
    this.stop()
  }

  /** start (or resume) reading; a no-op when done or already running. */
  start(): void {
    if (this.running || this.done) return
    this.running = true
    this.state.paused = false
    this.request()
  }

  /** stop pauses reading; replies of earlier requests are dropped. */
  stop(): void {
    this.running = false
    this.state.paused = true
    this.token++
    this.pending = false
    this.cancelTimer?.()
    this.cancelTimer = null
  }

  private next(): void {
    if (!this.running || this.done || this.cancelTimer) return
    this.cancelTimer = this.opts.schedule(() => {
      this.cancelTimer = null
      this.request()
    }, this.opts.every)
  }

  private request(): void {
    if (!this.running || this.done || this.pending) return
    const token = ++this.token
    this.pending = true
    const s = this.state
    const { session, toolId, task } = this.opts
    const address = s.id ? { id: s.id } : { toolId, task }
    this.opts
      .call({ session, ...address, revision: s.revision })
      .then(
        (v) => {
          if (token !== this.token) return
          this.pending = false
          this.apply(v)
          if (this.done) this.stop()
          else this.next()
        },
        (e) => {
          if (token !== this.token) return
          this.pending = false
          this.failed(e)
        },
      )
  }

  private apply(v: WorkerTranscript): void {
    const s = this.state
    s.paused = false
    if (s.id && v.id !== s.id) return this.retire(STALE)
    if (!s.id && typeof v.id === 'string') s.id = v.id
    if (v.unchanged) {
      s.busy = !!v.busy
      s.ended = !!v.ended
      s.loaded = true
      return
    }
    s.loaded = true
    Object.assign(s, recording(v))
  }

  private failed(e: unknown): void {
    const code = errorCode(e)
    // A local timeout can leave the socket open. This read is idempotent;
    // a disconnect or changed binding cancels the timer via stop().
    if (code === Codes.Unknown && isMoguError(e) && e.local) {
      this.state.paused = true
      this.next()
      return
    }
    // Offline or a lost reply: not a property of the recording. Pause; the
    // page resumes once connected again.
    if (code === LocalCodes.NotConnected || code === Codes.Unknown || !isMoguError(e)) {
      this.stop()
      return
    }
    let reason = e.reason
    if (code === Codes.UnknownMethod) reason = OLD_DAEMON
    else if (code === Codes.NotFound) reason = NOT_LISTED
    else if (!reason) reason = R.Failed
    this.retire(reason)
  }
}

const reasonLabel = messages({
  [R.NotLive]: ['Pi is not running for this session; the recording can be read only while it runs', '该会话的 Pi 未运行，只有运行时才能读取记录'],
  [R.Unsupported]: ['Reading Worker sessions is unavailable (needs the Worker and pi-ui extensions)', 'Worker 会话读取能力不可用（需要 Worker 与 pi-ui 扩展）'],
  [R.NotRecorded]: ['This task saved no session recording', '该任务未保存会话记录'],
  [R.Missing]: ['The recording file is missing or was cleaned up', '记录文件不存在或已清理'],
  [R.Denied]: ['No permission to read the recording', '无权读取会话记录'],
  [R.Invalid]: ['The recording is invalid', '会话记录格式无效'],
  [OLD_DAEMON]: ['This daemon cannot read Worker sessions', '当前 daemon 不支持读取 Worker 会话'],
  [NOT_LISTED]: ["The session no longer lists this task's recording", '会话中找不到该任务的记录'],
  [NESTED]: ['Recordings of nested Worker tasks are not available', '嵌套 Worker 任务的记录不可用'],
  [STALE]: ['The connection or session changed; open the task again to read it', '连接或会话已变化，请重新打开该任务以读取'],
})

/** reasonText explains a reason code in the UI language (Go workerReasonText). */
export function reasonText(reason: string): string {
  return reasonLabel(reason) ?? t('Reading the recording failed', '会话记录读取失败')
}

/** modelTitle is the model without its provider. */
export function modelTitle(model: string): string {
  const at = model.indexOf('/')
  return at >= 0 && at < model.length - 1 ? model.slice(at + 1) : model
}

/** statusText is the page's status line (Go workerStatus). */
export function statusText(s: PollState): string {
  let text: string
  if (!s.loaded) text = t('Reading…', '正在读取…')
  else if (s.incomplete) text = t('Incomplete recording · read-only', '记录不完整 · 只读')
  else if (s.ended) text = t('Read-only', '只读') + (s.status ? ' · ' + s.status : '')
  else text = t('Live · read-only', '实时 · 只读')
  const model = modelTitle(s.model)
  return model ? text + ' · ' + model : text
}

/** incompleteNote is the warning under an incomplete recording. */
export function incompleteNote(s: PollState): string {
  let note = t('Incomplete recording', '记录不完整')
  if (s.status) note += ' · ' + s.status
  if (s.failed || s.reason) note += ' · ' + reasonText(s.reason)
  return s.failed ? note + t(' · keeping what was read', ' · 保留已读取内容') : note
}
