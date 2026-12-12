/** Idempotent installation, including reentrant calls from setup hooks. */
export function once(install: () => void) {
  let installed = false
  return () => {
    if (installed) return
    installed = true
    install()
  }
}
