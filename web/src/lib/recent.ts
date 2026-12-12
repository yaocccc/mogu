/** Remember the last limit writes. Reusing the same key refreshes its position. */
export function remember<T>(map: Map<string, T>, key: string, value: T, limit: number): T {
  map.delete(key)
  map.set(key, value)
  if (map.size > limit) map.delete(map.keys().next().value!)
  return value
}
