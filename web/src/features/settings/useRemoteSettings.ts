import { computed, onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { oneLine } from '@/lib/format'
import { errorMessage } from '@/protocol/errors'
import { connection, onEvent } from '@/stores/connection'
import { toast } from '@/stores/ui'

export interface RemoteSettingsOptions<T> {
  load: () => Promise<T>
  event: string
  writeErrorPrefix: () => string
  onLoaded?: (value: T) => void
  onReset?: () => void
  /** When true, failed reads clear data (default true). */
  clearOnError?: boolean
  /** When true, writes wait for an in-flight read instead of superseding it. */
  blockWriteWhileBusy?: boolean
}

/**
 * Shared single-flight lifecycle for daemon-wide settings pages:
 * tracks connection generation, coalesces live invalidation events,
 * ignores stale replies, and reports unconfirmed writes via toast.
 */
export function useRemoteSettings<T>(opts: RemoteSettingsOptions<T>) {
  const open = computed(() => connection.state === 'open')
  const generation = computed(() => (open.value ? connection.generation : null))
  const data = ref<T>() as Ref<T | undefined>
  const saving = ref(false)
  const reading = ref(false)
  const error = ref('')

  let request = 0
  let readingId = 0
  let invalidated = false

  async function refresh() {
    if (generation.value === null) return
    if (readingId || saving.value) {
      invalidated = true
      return
    }
    invalidated = false
    const id = ++request
    readingId = id
    reading.value = true
    error.value = ''
    try {
      const result = await opts.load()
      if (id === request && !invalidated) {
        data.value = result
        opts.onLoaded?.(result)
      }
    } catch (e) {
      if (id !== request || invalidated) return
      if (opts.clearOnError !== false) data.value = undefined
      error.value = oneLine(errorMessage(e))
    } finally {
      if (readingId === id) {
        readingId = 0
        reading.value = false
        if (invalidated) void refresh()
      }
    }
  }

  async function mutate(write: () => Promise<T>, onSuccess?: (result: T) => void) {
    if (generation.value === null || saving.value || (opts.blockWriteWhileBusy && readingId)) return
    const id = ++request
    saving.value = true
    error.value = ''
    try {
      const result = await write()
      if (id === request) {
        data.value = result
        opts.onLoaded?.(result)
        onSuccess?.(result)
      }
    } catch (e) {
      if (id !== request) return
      toast('warning', opts.writeErrorPrefix() + oneLine(errorMessage(e)))
      invalidated = true
    } finally {
      if (id === request) {
        saving.value = false
        if (invalidated) void refresh()
      }
    }
  }

  watch(generation, () => {
    request++
    readingId = 0
    reading.value = false
    saving.value = false
    invalidated = false
    data.value = undefined
    error.value = ''
    opts.onReset?.()
    void refresh()
  }, { immediate: true })

  const unsubscribe = onEvent(opts.event, () => void refresh())
  onBeforeUnmount(() => {
    request++
    readingId = 0
    unsubscribe()
  })

  return { open, generation, data, saving, busy: computed(() => saving.value || reading.value), error, refresh, mutate }
}
