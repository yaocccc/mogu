<script setup lang="ts">
import { t } from '@/lib/i18n'
import { IconButton } from '@/ui'

defineProps<{ title: string; back?: boolean }>()
defineEmits<{ cancel: [] }>()
</script>

<template>
  <div class="flex items-center gap-2">
    <IconButton
      v-if="back" type="button" icon="back" :size="14" data-testid="daemon-form-back"
      class="-ml-1 flex h-7 w-7 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg"
      :aria-label="t('Back', '返回')" @click="$emit('cancel')"
    />
    <h3 class="min-w-0 truncate text-sm font-semibold">{{ title }}</h3>
  </div>
</template>
