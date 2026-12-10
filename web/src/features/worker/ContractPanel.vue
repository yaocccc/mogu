<script setup lang="ts">
import { reactive, ref } from 'vue'
import { t } from '@/lib/i18n'
import { Icon, Markdown } from '@/ui'
import { FOLD_KEEP, fenced, fieldMarkdown, foldable, type Contract } from './format'

/**
 * The task contract of a Worker recording (its first message), formatted
 * like the terminal client's worker_format.go. It starts folded to one line;
 * long lists inside fold to their first items. Values are shown as sent.
 */
const props = defineProps<{ contract: Contract }>()
const open = ref(false)
const expanded = reactive<Record<string, boolean>>({})
const objective = () => props.contract.fields.find((f) => f.key === 'title' || f.key === 'objective')
function preview(): string {
  const f = objective()
  return f && (f.kind === 'inline' || f.kind === 'text') ? f.text.split('\n')[0] : ''
}
</script>

<template>
  <section class="border-b border-line bg-panel/60" data-testid="worker-contract">
    <button class="flex w-full items-center gap-2 px-4 py-2 text-left text-meta hover:bg-hover/60" :aria-expanded="open" @click="open = !open">
      <Icon :name="open ? 'chevron-down' : 'chevron-right'" :size="13" class="text-dim" />
      <span class="shrink-0 font-medium">{{ t('Task contract', '任务契约') }}</span>
      <span v-if="!open" class="min-w-0 truncate text-muted">{{ preview() }}</span>
    </button>
    <div v-if="open" class="max-h-[45vh] space-y-1 overflow-y-auto px-4 pb-3 text-control select-text">
      <p v-if="contract.prefix" class="text-meta text-muted">{{ contract.prefix }}</p>
      <template v-for="f in contract.fields" :key="f.key">
        <Markdown compact :text="fieldMarkdown(f, foldable(f) && !expanded[f.key] ? FOLD_KEEP : undefined)" />
        <button
          v-if="foldable(f) && f.kind === 'list'"
          class="mb-1 ml-5 text-meta text-accent hover:underline"
          data-testid="contract-fold"
          @click="expanded[f.key] = !expanded[f.key]"
        >
          {{ expanded[f.key] ? t('Collapse list', '收起列表') : t('Show ' + (f.items.length - FOLD_KEEP) + ' more', '展开剩余 ' + (f.items.length - FOLD_KEEP) + ' 项') }}
        </button>
      </template>
      <Markdown v-if="contract.remainder" compact :text="contract.remainder" />
      <Markdown v-if="contract.schema" compact :text="fenced(contract.schema, 'json')" />
    </div>
  </section>
</template>
