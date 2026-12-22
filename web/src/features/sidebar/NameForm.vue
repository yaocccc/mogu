<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Methods, type ProjectRef } from '@/protocol/types'
import { errorMessage } from '@/protocol/errors'
import { call } from '@/stores/connection'
import { daemon } from '@/stores/daemon'
import { workspace } from '@/stores/workspace'
import { displayPath } from '@/lib/format'
import { t } from '@/lib/i18n'
import { Button, Modal } from '@/ui'
import { addProject, renameProject, renameSession, type SessionTarget } from './actions'
import { dirCandidates, dirName, typedPath } from './history'

/**
 * Name a session or project. Only a new project needs a directory on the
 * daemon host, completed with fs.dirs; "~" is expanded by the daemon.
 */
const props = defineProps<{ setup?: boolean; rename?: ProjectRef | null; target?: SessionTarget }>()
const emit = defineEmits<{ close: []; added: [] }>()

const home = computed(() => daemon.info?.home ?? '')
const startDir = workspace.cwd || daemon.info?.defaultCwd || ''
const name = ref(props.target?.title ?? props.rename?.name ?? dirName(startDir))
const path = ref(props.rename ? props.rename.cwd : startDir ? displayPath(startDir, home.value).replace(/\/?$/, '/') : '~/')
const error = ref('')
const busy = ref(false)
const nameTouched = ref(!!props.rename)

const title = computed(() => {
  if (props.target) return t('Rename session', '重命名会话')
  if (props.rename) return t('Rename project', '重命名项目')
  return props.setup ? t('Set up a project', '设置项目') : t('Add project', '添加项目')
})

// ---- path completion ----
const candidates = ref<string[]>([])
const active = ref(0)
const pathFocused = ref(false)
let seq = 0

function query() {
  const typed = path.value.trim()
  const mine = ++seq
  if (!typedPath(typed)) {
    candidates.value = []
    return
  }
  call(Methods.FSDirs, { path: typed })
    .then((v) => {
      if (mine !== seq || path.value.trim() !== typed) return
      candidates.value = dirCandidates(typed, v.dir, v.entries ?? [], home.value)
      active.value = 0
    })
    .catch(() => {
      if (mine === seq) candidates.value = []
    })
}
watch(path, (p, _, cleanup) => {
  if (!nameTouched.value && !props.rename) name.value = dirName(p.trim().replace(/^~$/, home.value))
  const timer = setTimeout(query, 120)
  cleanup(() => clearTimeout(timer))
})

function accept(c: string) {
  path.value = c
  candidates.value = []
}

function onPathKey(e: KeyboardEvent) {
  const n = candidates.value.length
  if (!n || e.isComposing) return
  if (e.key === 'Tab' && !e.shiftKey) accept(candidates.value[active.value])
  else if (e.key === 'ArrowDown') active.value = (active.value + 1) % n
  else if (e.key === 'ArrowUp') active.value = (active.value - 1 + n) % n
  else return
  e.preventDefault()
}

function resolved(p: string): string {
  const v = p.trim()
  if (!v || typedPath(v)) return v.length > 1 ? v.replace(/\/+$/, '') : v
  const base = (workspace.cwd || daemon.info?.defaultCwd || '').replace(/\/+$/, '')
  return base + '/' + v.replace(/\/+$/, '')
}

async function save() {
  if (busy.value && !props.target) return
  const n = name.value.trim()
  if (!n || /[\r\n]/.test(props.target ? n : name.value)) {
    error.value = t('Name required (one line).', '需要名称（单行）。')
    return
  }
  busy.value = true
  error.value = ''
  try {
    if (props.target) await renameSession(props.target, n)
    else if (props.rename) await renameProject(props.rename, n)
    else {
      const cwd = resolved(path.value)
      if (!cwd) {
        error.value = t('Root directory required.', '需要根目录。')
        return
      }
      if (await addProject(n, cwd)) emit('added')
    }
    emit('close')
  } catch (e) {
    error.value = (props.rename || props.target ? t('Cannot rename: ', '无法重命名：') : t('Cannot save project: ', '无法保存项目：')) + errorMessage(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :title="title" :width="target ? '28rem' : rename ? '30rem' : '34rem'" @close="emit('close')">
    <form :class="target ? 'space-y-2' : 'space-y-4'" :data-testid="target ? undefined : 'project-form'" @submit.prevent="save">
      <p v-if="setup" class="text-sm text-muted">
        {{ t('Projects name the directories you work in. Sessions, history and new drafts follow the selected project.', '项目为常用目录命名。会话、历史和新草稿都跟随所选项目。') }}
      </p>
      <template v-if="target">
        <label class="block text-xs font-medium text-muted" for="mg-session-name">{{ t('Name', '名称') }}</label>
        <input
          id="mg-session-name"
          v-model="name"
          autofocus
          maxlength="200"
          class="w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm outline-none focus:border-accent"
          data-testid="rename-input"
        />
      </template>
      <div v-else class="space-y-1.5">
        <label class="block text-xs font-medium text-muted" for="mg-project-name">{{ t('Name', '名称') }}</label>
        <input
          id="mg-project-name"
          v-model="name"
          :autofocus="!!rename"
          maxlength="120"
          class="w-full rounded-lg border border-line bg-surface px-3 py-2 text-sm outline-none focus:border-accent"
          data-testid="project-name"
          @input="nameTouched = true"
        />
      </div>
      <div v-if="!target && !rename" class="space-y-1.5">
        <label class="block text-xs font-medium text-muted" for="mg-project-path">{{ t('Path on the daemon host', 'daemon 主机上的路径') }}</label>
        <!-- The candidates hang right under the input, over the hint and the
             room kept below it. -->
        <div class="relative">
          <input
            id="mg-project-path"
            v-model="path"
            autofocus
            spellcheck="false"
            autocomplete="off"
            class="w-full rounded-lg border border-line bg-surface px-3 py-2 font-mono text-[13px] outline-none focus:border-accent"
            data-testid="project-path"
            role="combobox"
            :aria-expanded="pathFocused && candidates.length > 0"
            aria-controls="mg-project-dirs"
            @keydown="onPathKey"
            @focus="pathFocused = true"
            @blur="pathFocused = false"
          />
          <ul
            v-if="pathFocused && candidates.length"
            id="mg-project-dirs"
            role="listbox"
            class="absolute inset-x-0 top-full z-10 mt-1 max-h-32 overflow-y-auto rounded-lg border border-line bg-elevated py-1 shadow-pop"
            data-testid="project-dirs"
          >
            <li
              v-for="(c, i) in candidates"
              :key="c"
              role="option"
              :aria-selected="i === active"
              class="cursor-pointer truncate px-3 py-1 font-mono text-xs"
              :class="i === active ? 'bg-selected text-fg' : 'text-muted hover:bg-hover'"
              @mouseenter="active = i"
              @mousedown.prevent="accept(c)"
            >
              {{ c }}
            </li>
          </ul>
        </div>
        <p class="text-[11px] text-dim">{{ t('Tab completes · relative paths start at the current project', 'Tab 补全 · 相对路径从当前项目开始') }}</p>
        <!-- The dialog clips what hangs below it: keep room for about five
             candidates (the list scrolls beyond that). -->
        <div class="h-24" aria-hidden="true" />
      </div>
      <p v-if="error" class="text-xs text-danger" role="alert" :data-testid="target ? undefined : 'project-error'">{{ error }}</p>
      <button v-if="!target" type="submit" class="hidden" />
    </form>
    <template #footer>
      <Button variant="ghost" @click="emit('close')">{{ setup ? t('Later', '稍后') : t('Cancel', '取消') }}</Button>
      <Button variant="primary" :disabled="busy" :data-testid="target ? 'rename-save' : 'project-save'" @click="save">
        {{ target || rename ? t('Save', '保存') : setup ? t('Create project', '创建项目') : t('Add', '添加') }}
      </Button>
    </template>
  </Modal>
</template>
