const teardowns: Array<() => void> = []
const resets: Array<() => void> = []

/** Registers a cleanup hook run between unit tests instead of vi.resetModules(). */
export function registerTestReset(fn: () => void, phase: 'teardown' | 'reset' = 'reset'): void {
  if (import.meta.env.MODE === 'test') {
    ;(phase === 'teardown' ? teardowns : resets).push(fn)
  }
}

/** Resets all registered module singletons without reloading the module graph. */
export function resetAllTestStores(clearStorage?: () => void): void {
  for (const fn of teardowns) fn()
  clearStorage?.()
  for (const fn of resets) fn()
}
