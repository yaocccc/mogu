import { computed } from 'vue'

/** Lazy reactive lookup with Array.find's first-match semantics. */
export function lookup<T>(rows: () => readonly T[], key: (row: T) => string | undefined) {
  const index = computed(() => {
    const result = new Map<string, T>()
    for (const row of rows()) {
      const id = key(row)
      if (id !== undefined && !result.has(id)) result.set(id, row)
    }
    return result
  })
  return (id: string) => index.value.get(id)
}
