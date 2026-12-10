<script setup lang="ts">
import { computed } from 'vue'
import { language, t } from '@/lib/i18n'
import type { Language } from '@/lib/i18n'
import { setLanguage, setSidebarSide, ui } from '@/stores/ui'
import Segmented from './Segmented.vue'
import ThemePicker from './ThemePicker.vue'

const lang = computed({ get: () => language.value, set: (v: Language) => setLanguage(v) })
const side = computed({ get: () => ui.sidebarSide, set: (v: 'left' | 'right') => setSidebarSide(v) })
</script>

<template>
  <div class="space-y-3 text-sm">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <span>{{ t('Language', '语言') }}</span>
      <Segmented v-model="lang" :options="[{ value: 'en', label: 'English' }, { value: 'zh', label: '简体中文' }]" />
    </div>
    <div class="flex flex-wrap items-center justify-between gap-2">
      <span>{{ t('Sidebar', '侧栏') }}</span>
      <Segmented
        v-model="side"
        :options="[
          { value: 'left', label: t('Left', '左侧') },
          { value: 'right', label: t('Right', '右侧') },
        ]"
      />
    </div>
    <div class="space-y-2 pt-1">
      <span>{{ t('Theme', '主题') }}</span>
      <ThemePicker />
    </div>
  </div>
</template>
