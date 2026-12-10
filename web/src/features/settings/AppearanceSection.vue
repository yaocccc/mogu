<script setup lang="ts">
import { computed } from 'vue'
import { language, t } from '@/lib/i18n'
import type { Language } from '@/lib/i18n'
import { COLUMN_WIDTHS, setColumnWidth, setLanguage, setShowThinking, setSidebarSide, ui, type ColumnWidth } from '@/stores/ui'
import Segmented from './Segmented.vue'
import ThemePicker from './ThemePicker.vue'

const lang = computed({ get: () => language.value, set: (v: Language) => setLanguage(v) })
const side = computed({ get: () => ui.sidebarSide, set: (v: 'left' | 'right') => setSidebarSide(v) })
const width = computed({ get: () => String(ui.columnWidth), set: (v: string) => setColumnWidth(Number(v) as ColumnWidth) })
const widths = COLUMN_WIDTHS.map((w) => ({ value: String(w), label: String(w) }))
const thinking = computed({ get: () => (ui.showThinking ? 'show' : 'hide'), set: (v: 'show' | 'hide') => setShowThinking(v === 'show') })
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
    <div class="flex flex-wrap items-center justify-between gap-2" data-testid="setting-width">
      <span :title="t('The widest the conversation gets, in px (/width)', '对话区最大宽度，单位 px（/width）')">{{ t('Content width', '内容宽度') }}</span>
      <Segmented v-model="width" :options="widths" />
    </div>
    <div class="flex flex-wrap items-center justify-between gap-2" data-testid="setting-thinking">
      <span :title="t('Show the model\'s thinking in conversations (/thoughts)', '在对话中显示模型的思考过程（/thoughts）')">{{ t('Thinking process', '思考过程') }}</span>
      <Segmented
        v-model="thinking"
        :options="[
          { value: 'show', label: t('Show', '显示') },
          { value: 'hide', label: t('Hide', '隐藏') },
        ]"
      />
    </div>
    <div class="space-y-2 pt-1">
      <span>{{ t('Theme', '主题') }}</span>
      <ThemePicker />
    </div>
  </div>
</template>
