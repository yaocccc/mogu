import { createApp, watch } from 'vue'
import { androidApp, installAndroidBack, syncAndroidBars } from './lib/android'
import { androidReady } from './lib/androidUpdate'
import favicon from '../public/favicon.svg?raw'
import './styles/main.css'
import App from './shell/App.vue'
import { installDaemonStore } from './stores/daemon'
import { installDaemonsStore } from './stores/daemons'
import { installSessionStore } from './stores/sessions'
import { installWorkspaceStore } from './stores/workspace'
import { loadUIPrefs, ui } from './stores/ui'
import { installFeatures } from './features'
import { syncWorkingAnimations } from './lib/sweep'
import { discardLegacyImageDatabase } from './features/composer/images'

discardLegacyImageDatabase()
loadUIPrefs()
// The tab icon uses the same SVG as Logo.vue, but cannot inherit page colors.
const icon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
if (icon) watch(() => ui.palette, () => {
  const accent = getComputedStyle(document.documentElement).getPropertyValue('--mg-accent').trim()
  if (/^#[\da-f]{6}$/i.test(accent)) {
    icon.href = 'data:image/svg+xml,' + encodeURIComponent(favicon.replace(/fill="[^"]*"/, `fill="${accent}"`))
  }
}, { immediate: true })

installDaemonStore()
installDaemonsStore()
installWorkspaceStore()
installSessionStore()
installFeatures()
syncWorkingAnimations()

createApp(App).mount('#app')
if (androidApp) {
  void installAndroidBack().then(androidReady)
  watch(() => [ui.palette, ui.drawerOpen], () => syncAndroidBars(ui.drawerOpen), { immediate: true })
}
