/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Opt-in private HTTP origin (protocol/auth.ts), e.g. http://10.147.83.2:8443 */
  readonly VITE_MOGU_PRIVATE_HTTP_ORIGIN?: string
  /** Other private daemons this page may reach, e.g. ws://192.168.31.141:8888 (comma separated) */
  readonly VITE_MOGU_PRIVATE_WS_ORIGINS?: string
}

declare module '*.vue' {
  import type { DefineComponent } from 'vue'
  const component: DefineComponent<object, object, unknown>
  export default component
}
