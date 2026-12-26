import { registerTestReset } from './testReset'

let n = 0
/** A client-local unique id (tabs, toasts, layers). */
export function localId(prefix = 'x'): string {
  n++
  return prefix + '-' + Date.now().toString(36) + '-' + n.toString(36)
}

registerTestReset(() => { n = 0 })
