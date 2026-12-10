import { createApp } from 'vue'
import './styles/main.css'
import App from './shell/App.vue'
import { installDaemonStore } from './stores/daemon'
import { installDaemonsStore } from './stores/daemons'
import { installSessionStore } from './stores/sessions'
import { installWorkspaceStore } from './stores/workspace'
import { loadUIPrefs } from './stores/ui'
import { installFeatures } from './features'

loadUIPrefs()
installDaemonStore()
installDaemonsStore()
installWorkspaceStore()
installSessionStore()
installFeatures()

createApp(App).mount('#app')
