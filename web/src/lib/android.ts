// Only the APK and its local update ZIP carry this marker. The same JS
// runs in browsers without enabling any native or private-LAN behavior.
export const androidBuild = typeof document === 'undefined' ? '' :
  document.head.querySelector<HTMLMetaElement>('meta[name="mogu-android"]')?.content ?? ''
export const androidApp = /^[a-f0-9]{64}$/.test(androidBuild)

interface PairScanner {
  scan(options: { prompt: string }): Promise<{ text?: string }>
}
let scanner: PairScanner | undefined

export async function scanPairCode(prompt: string): Promise<string | undefined> {
  const { registerPlugin } = await import('@capacitor/core')
  scanner ??= registerPlugin<PairScanner>('PairScanner')
  return (await scanner.scan({ prompt })).text
}

interface MoguWindow {
  setBars(options: { color: string }): Promise<void>
}
let nativeWindow: MoguWindow | undefined

export async function syncAndroidBars(drawerOpen: boolean) {
  const { registerPlugin } = await import('@capacitor/core')
  nativeWindow ??= registerPlugin<MoguWindow>('MoguWindow')
  const style = getComputedStyle(document.documentElement)
  // The CSS minifier can shorten #RRGGBB to #RGB; Android only parses the long form.
  const value = style.getPropertyValue(drawerOpen ? '--mg-sidebar' : '--mg-bg').trim()
  const color = value.replace(/^#([\da-f])([\da-f])([\da-f])$/i, '#$1$1$2$2$3$3')
  if (/^#[\da-f]{6}$/i.test(color)) await nativeWindow.setBars({ color })
}

export async function installAndroidBack() {
  const { App } = await import('@capacitor/app')
  await App.addListener('backButton', () => {
    // Reuse the shell's Escape stack, but never dispatch to an arbitrary
    // focused control: Escape in the composer can interrupt a running task.
    const target = document.querySelector('[role="menu"]') ??
      document.querySelector('[data-android-back]') ?? document.body
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    if (target.dispatchEvent(escape)) void App.minimizeApp()
  })
}
