<script setup lang="ts">
import { dismissToast, ui } from '@/stores/ui'
import { t as translate } from '@/lib/i18n'
import { Icon, IconButton } from '@/ui'

const icon = { info: 'info', success: 'check', warning: 'alert', error: 'alert' } as const
</script>

<template>
  <div class="pointer-events-none fixed inset-x-0 top-3 z-[60] flex flex-col items-center gap-2 px-3" aria-live="polite" data-testid="toasts">
    <TransitionGroup enter-from-class="opacity-0 -translate-y-1" leave-to-class="opacity-0" enter-active-class="transition" leave-active-class="transition">
      <div
        v-for="t in ui.toasts"
        :key="t.id"
        class="pointer-events-auto flex max-w-lg items-start gap-2 rounded-card border border-line bg-elevated px-3.5 py-2.5 text-control shadow-pop"
        :role="t.level === 'error' ? 'alert' : 'status'"
        :data-level="t.level"
      >
        <Icon
          :name="icon[t.level]"
          :size="15"
          class="mt-0.5"
          :class="{ 'text-danger': t.level === 'error', 'text-warning': t.level === 'warning', 'text-success': t.level === 'success', 'text-accent': t.level === 'info' }"
        />
        <span class="min-w-0 flex-1 whitespace-pre-wrap break-words">
          <span v-if="t.title" class="font-medium">「{{ t.title }}」</span>{{ t.text }}
        </span>
        <button v-if="t.undo" class="shrink-0 font-medium text-accent hover:underline" @click="t.undo">{{ translate('Undo', '撤销') }}</button>
        <IconButton v-else icon="x" :size="13" class="-mr-1 rounded p-0.5 text-dim hover:text-fg" @click="dismissToast(t.id)" />
      </div>
    </TransitionGroup>
  </div>
</template>
