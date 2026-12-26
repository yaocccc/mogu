<script setup lang="ts">
import { computed, ref } from 'vue'
import { relativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { daemon } from '@/stores/daemon'
import { Icon, Spinner } from '@/ui'
import { useClock } from '@/ui/timing'
import { tasks } from './tasks'

const query = ref('')
const now = useClock(30_000)
const searchLabel = computed(() => t('Search tasks, projects or hosts', '搜索任务、项目或主机'))
const groups = computed(() => {
  const term = query.value.trim().toLowerCase()
  const rows = term ? tasks.value.filter(task =>
    [task.title, task.project, task.cwd, task.host, task.preview].some(text => text.toLowerCase().includes(term))
  ) : tasks.value
  return [
    { kind: 'waiting', label: t('Waiting for you', '待回复'), icon: 'question', color: 'text-warning' },
    { kind: 'unread', label: t('Unread updates', '未读更新'), icon: 'inbox', color: 'text-accent' },
    { kind: 'working', label: t('In progress', '进行中'), icon: 'clock', color: 'text-muted' },
  ].map(group => ({ ...group, rows: rows.filter(task => task.kind === group.kind) }))
    .filter(group => group.rows.length)
})
</script>

<template>
  <div class="absolute inset-0 overflow-y-auto scroll-pt-(--mg-header-inset) pt-(--mg-header-inset)" data-testid="inbox">
    <div class="mx-auto max-w-3xl px-4 pt-3 pb-10 sm:px-6 md:pt-6">
      <label v-if="tasks.length || query" class="flex items-center gap-2 rounded-control border border-line bg-surface px-3 text-muted focus-within:border-accent">
        <Icon name="search" :size="16" />
        <input v-model="query" type="search" autocomplete="off" :spellcheck="false"
          :placeholder="searchLabel" :aria-label="searchLabel" data-testid="inbox-search"
          class="min-h-10 min-w-0 flex-1 bg-transparent text-control text-fg placeholder:text-muted max-md:min-h-11 max-md:text-base" />
      </label>

      <div v-if="!groups.length" class="flex flex-col items-center gap-2 py-16 text-center text-control text-muted" role="status">
        <Spinner v-if="daemon.loadingLive" class="size-5" />
        <template v-else-if="query.trim()">{{ t('No matching tasks', '没有匹配的任务') }}</template>
        <template v-else>
          <Icon name="inbox" :size="32" class="mb-1 text-dim" />
          <p class="font-medium text-fg">{{ t('Inbox is empty', '收件箱为空') }}</p>
          <p>{{ t('Tasks in progress, questions and unread updates appear here.', '进行中的任务、待回复的问题和未读更新会显示在这里。') }}</p>
        </template>
      </div>

      <section v-for="group in groups" :key="group.kind" class="mt-6">
        <h2 class="mb-2 flex items-center gap-2 text-control font-medium">
          <Icon :name="group.icon" :class="group.color" :size="17" />
          {{ group.label }}
          <span class="text-meta tabular-nums text-muted">{{ group.rows.length }}</span>
        </h2>
        <ul class="divide-y divide-line rounded-card border border-line bg-surface">
          <li v-for="task in group.rows" :key="task.key" class="first:rounded-t-card last:rounded-b-card">
            <button class="flex w-full items-center gap-3 rounded-[inherit] px-3 py-3 text-left hover:bg-hover sm:px-4"
              data-testid="inbox-task" :data-kind="task.kind" @click="task.open">
              <span class="min-w-0 flex-1">
                <span class="block truncate text-control font-medium" :title="task.title">{{ task.title }}</span>
                <span v-if="task.preview" class="mt-0.5 block truncate text-ui text-muted">{{ task.preview }}</span>
                <span class="mt-1 flex items-center gap-1.5 text-meta text-muted">
                  <Icon v-if="task.project" name="folder" :size="13" />
                  <bdi class="truncate" :title="task.cwd">{{ task.project }}</bdi>
                  <bdi v-if="task.host" class="max-w-[45%] truncate rounded bg-line/30 px-1.5">{{ task.host }}</bdi>
                  <span v-if="task.at" class="ml-auto shrink-0 tabular-nums">{{ relativeTime(task.at, now) }}</span>
                </span>
              </span>
              <Icon name="chevron-right" :size="15" class="text-dim" />
            </button>
          </li>
        </ul>
      </section>
    </div>
  </div>
</template>
