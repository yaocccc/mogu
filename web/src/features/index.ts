/**
 * Installs every feature: each src/features/<name>/index.ts runs its
 * registrations when imported. Features talk to the app only through
 * src/ext, src/stores, src/ui and src/lib — never through each other's files.
 */
let installed = false

export function installFeatures(): void {
  if (installed) return
  installed = true
  const modules = import.meta.glob<{ install?: () => void }>('./*/index.ts', { eager: true })
  for (const path of Object.keys(modules).sort()) {
    try {
      modules[path].install?.()
    } catch (e) {
      console.error('mogu: feature failed to install', path, e)
    }
  }
}
