<script setup lang="ts">
import { language, t } from '@/lib/i18n'
import { COLUMN_WIDTHS, setColumnWidth, setLanguage, setShowThinking, setSidebarSide, ui } from '@/stores/ui'
import { ChoiceSetting } from '@/ui'
import ThemePicker from './ThemePicker.vue'

const widths = COLUMN_WIDTHS.map(w => [w, String(w)] as const)
</script>

<template>
  <div class="space-y-3 text-sm">
    <ChoiceSetting :label="t('Language', '语言')" :value="language" @select="setLanguage"
      :options="[['en', 'English'], ['zh', '简体中文']]" />
    <ChoiceSetting :label="t('Sidebar', '侧栏')" :value="ui.sidebarSide" @select="setSidebarSide"
      :options="[['left', t('Left', '左侧')], ['right', t('Right', '右侧')]]" />
    <ChoiceSetting data-testid="setting-width" :label="t('Content width', '内容宽度')"
      :hint="t('The widest the conversation gets, in px (/width)', '对话区最大宽度，单位 px（/width）')"
      :value="ui.columnWidth" :options="widths" @select="setColumnWidth" />
    <ChoiceSetting data-testid="setting-thinking" :label="t('Thinking process', '思考过程')"
      :hint="t('Show the model\'s thinking in conversations (/thoughts)', '在对话中显示模型的思考过程（/thoughts）')"
      :value="ui.showThinking" :options="[[true, t('Show', '显示')], [false, t('Hide', '隐藏')]]" @select="setShowThinking" />
    <div class="space-y-2 pt-1">
      <span>{{ t('Theme', '主题') }}</span>
      <ThemePicker />
    </div>
  </div>
</template>
