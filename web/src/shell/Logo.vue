<script setup lang="ts">
withDefaults(defineProps<{ size?: number }>(), { size: 24 })
</script>

<template>
  <svg :width="size" :height="size" viewBox="0 0 32 32" aria-hidden="true">
    <path d="M4 15c0-6.6 5.4-11 12-11s12 4.4 12 11c0 1.7-1.3 3-3 3H7c-1.7 0-3-1.3-3-3z" fill="var(--mg-accent)" />
    <circle cx="11" cy="11" r="2" fill="var(--mg-on-accent)" opacity="0.85" />
    <circle cx="20" cy="9" r="1.5" fill="var(--mg-on-accent)" opacity="0.85" />
    <circle cx="22.5" cy="13.5" r="1.2" fill="var(--mg-on-accent)" opacity="0.85" />
    <path d="M12 18h8v7a4 4 0 0 1-8 0z" fill="var(--mg-fg)" opacity="0.85" />
  </svg>
</template>
