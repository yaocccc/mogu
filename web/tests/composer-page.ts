// Load the components and actions together against the current page's stores.
export * as ext from '@/ext'
export { installFeatures } from '@/features'
export * as state from '@/features/composer/state'
export * as actions from '@/features/composer/actions'
export { default as Composer } from '@/features/composer/Composer.vue'
export { default as ModelControls } from '@/features/composer/ModelControls.vue'
export { default as HeaderStatus } from '@/features/composer/HeaderStatus.vue'
