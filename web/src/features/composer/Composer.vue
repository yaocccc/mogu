<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { COLUMN_CLASS, commands, findCommand, runCommand } from '@/ext'
import { Methods } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { abort, getTab, isBusy, setDraft, tabMeta, takeBackQueued, type Tab } from '@/stores/sessions'
import { toast, ui } from '@/stores/ui'
import { chatCwd } from '@/stores/workspace'
import { t } from '@/lib/i18n'
import { oneLine } from '@/lib/format'
import { listStep } from '@/ui/keys'
import { Icon, IconButton, Spinner } from '@/ui'
import { busyIntent, nextTurnChoice, submit, warnImageLimit } from './actions'
import { isPluginCommand, pluginPrefix, pluginSources, runPlugin } from './plugins'
import { fileItems, fileScope, filterFiles, mention, rankFiles, replaceRange, slashItems, slashQuery } from './completion'
import type { CompletionItem, SlashSource } from './completion'
import { IMAGE_TYPES, MAX_IMAGE_BYTES, dataURL, imageFiles, readImage, totalBytes } from './images'
import { isOnline } from './models'
import { queued } from './queue'
import { recallStep, type Recall } from './recall'
import { attachmentKey, attachmentsOf, composer, loadCommands, updateImages } from './state'
import ModelControls from './ModelControls.vue'
import { bindingKey, routed } from '@/stores/routes'
import RouteStatus from './RouteStatus.vue'
import StatusBar from './StatusBar.vue'
import { narrow, useSize } from '@/lib/media'

/**
 * Plain Enter follows this browser's setting. Shift+Enter and Ctrl+J
 * add a line. IME composition never sends; completion takes priority.
 * While the session runs, Enter and Send share the daemon's available
 * intents; when both steer and the next turn are available, Alt+Enter or
 * the Next turn option queues instead. Esc stops the run and Alt+↑
 * takes queued messages back. ↑ in an empty box recalls sent messages and ↓
 * goes back (recall.ts). "/" completes commands, "@" files. Images can
 * be pasted, dropped or attached.
 *
 * Controls and state are kept apart: inside the box only things you act on
 * (attach, model, thinking level, Stop, Send); extension widgets
 * go in the status line under it (StatusBar), and run
 * metrics in the working line above it (transcript feature, composer.above).
 */
const props = defineProps<{ tab: Tab | null }>()
const area = ref<HTMLTextAreaElement | null>(null)
const controlSize = computed(() => narrow.value ? 'size-10' : 'size-8')
const fileInput = ref<HTMLInputElement | null>(null)
const caret = ref(0)
const composing = ref(false)
const dragging = ref(false)

const text = computed({
  get: () => props.tab?.draft ?? '',
  set: (v: string) => props.tab && setDraft(props.tab.id, v),
})
const meta = computed(() => tabMeta(props.tab))
const busy = computed(() => isBusy(props.tab))
const readOnly = computed(() => !!meta.value?.readOnly)
const offline = computed(() => connection.state !== 'open')
const online = computed(() => isOnline(props.tab, meta.value?.phase))
const attachments = computed(() => attachmentsOf(props.tab?.id))
const queue = computed(() => queued(meta.value))
const intent = computed(() => busyIntent(props.tab))
const canSend = computed(
  () => !!props.tab && (!!text.value.trim() || attachments.value.length > 0) && !props.tab.sending && !readOnly.value && !offline.value,
)

// ---- completion ----

const dismissed = ref<string | null>(null)
const selected = ref(0)
const files = ref<{ key: string; items: CompletionItem[]; waiting: boolean }>({ key: '', items: [], waiting: false })
let fileVersion = 0
// The last complete answer for this mention: longer queries filter it locally.
// A full page (FILE_LIMIT) may be cut short, so it is never reused.
const FILE_LIMIT = 50
// fuzzy: the daemon echoed fuzzy:true, so narrowing re-ranks like it does.
let fileCache: { scope: string; query: string; files: string[]; fuzzy: boolean } | null = null

const slash = computed(() => slashQuery(text.value, caret.value))
const at = computed(() => (slash.value === null ? mention(text.value, caret.value) : null))

const slashSources = computed<SlashSource[]>(() => {
  const ctx = { tab: props.tab, args: '' }
  const client = commands()
  const own: SlashSource[] = client
    .filter((c) => !c.available || c.available(ctx))
    .map((c) => ({ name: c.name, description: c.description(), args: c.args, source: 'mogu', runnable: !c.args }))
  const handle = props.tab?.session ?? ''
  const pi: SlashSource[] = online.value ? (composer.commands[handle] ?? []).map((c) => ({ name: c.name, description: c.description ?? '', source: c.source })) : []
  const plugins = pluginSources(slash.value ?? '', new Set(client.map(c => c.name)))
  if (slash.value?.startsWith(pluginPrefix)) return plugins
  return [...own, ...plugins, ...pi.filter(c => c.name && !isPluginCommand(c.name))]
})

const kind = computed<'slash' | 'file' | null>(() => {
  if (dismissed.value === text.value) return null
  if (slash.value !== null) return 'slash'
  if (at.value && scope.value) return 'file'
  return null
})
const items = computed<CompletionItem[]>(() => {
  if (kind.value === 'slash') return slashItems(slashSources.value, slash.value ?? '')
  if (kind.value === 'file') return files.value.key === fileKey() ? files.value.items : []
  return []
})
const focused = ref(false)
const showList = computed(() => (!narrow.value || focused.value) && kind.value !== null && (items.value.length > 0 || (kind.value === 'file' && files.value.waiting)))

const scope = computed(() => fileScope(props.tab, chatCwd()))

function fileScopeKey() {
  const m = at.value
  const s = scope.value
  return m && s ? [props.tab?.id ?? '', bindingKey(props.tab), s.session, s.cwd ?? '', m.start].join('\u0000') : ''
}
function fileKey() {
  const s = fileScopeKey()
  return s ? s + '\u0000' + at.value!.query : ''
}
function showFiles(key: string, list: string[]) {
  files.value = { key, items: fileItems(list, { file: t('file', '文件'), dir: t('directory', '目录') }), waiting: false }
}

watch([kind, () => slash.value, () => at.value?.query], () => (selected.value = 0))
watch(text, (v) => {
  if (dismissed.value !== null && dismissed.value !== v) dismissed.value = null
  if (recall && recall.entries[recall.index] !== v) recall = null
})

// Pi commands of a running session load when "/" is typed.
watch(
  () => [kind.value === 'slash', bindingKey(props.tab), online.value] as const,
  ([typing]) => {
    if (typing) void loadCommands(props.tab)
  },
)

watch(
  () => (kind.value === 'file' ? fileKey() : ''),
  (key, _, cleanup) => {
    const version = ++fileVersion // any change voids an answer still in flight
    if (!key) {
      // The mention ended: forget it, so typing it again asks afresh.
      files.value = { key: '', items: [], waiting: false }
      fileCache = null
      return
    }
    const m = at.value!
    const where = scope.value!
    const scopeKey = fileScopeKey()
    if (fileCache?.scope !== scopeKey) fileCache = null
    const cache = fileCache
    if (cache && m.query.startsWith(cache.query)) {
      showFiles(key, cache.fuzzy ? rankFiles(cache.files, m.query) : filterFiles(cache.files, m.query))
      return
    }
    files.value = { ...files.value, waiting: true }
    const timer = setTimeout(async () => {
      try {
        // An older daemon rejects a draft (no session): no completion then.
        const v = await call(Methods.FSFiles, { ...where, query: m.query, limit: FILE_LIMIT, fuzzy: true })
        if (version !== fileVersion) return
        const list = v?.files ?? []
        if (list.length < FILE_LIMIT) fileCache = { scope: scopeKey, query: m.query, files: list, fuzzy: v?.fuzzy === true }
        showFiles(key, list)
      } catch {
        if (version === fileVersion) files.value = { key, items: [], waiting: false }
      }
    }, 120)
    cleanup(() => clearTimeout(timer))
  },
)

function syncCaret() {
  const el = area.value
  if (el) caret.value = el.selectionStart ?? el.value.length
}

function setCaret(pos: number) {
  nextTick(() => {
    const el = area.value
    if (!el) return
    el.focus()
    el.setSelectionRange(pos, pos)
    caret.value = pos
  })
}

function accept(item: CompletionItem) {
  const value = text.value
  const command = kind.value === 'slash'
  const start = command ? 0 : at.value?.start
  if (start === undefined) return
  // A slash completion replaces only the command, preserving arguments and their separator.
  const end = command ? value.match(/^\S*/)![0].length : caret.value
  const spaced = command && value[end] === ' '
  const r = replaceRange(value, start, end, spaced ? item.insert.trimEnd() : item.insert)
  text.value = r.text
  if (command || !item.again) dismissed.value = r.text
  setCaret(r.caret + (spaced ? 1 : 0))
}

// Measure wrapping at the compact width even while the editor spans the
// whole row. Measuring the expanded width instead would make it oscillate.
const lineProbe = ref<HTMLElement | null>(null)
const lineHeight = useSize(lineProbe, 'clientHeight')
const compactWidth = useSize(lineProbe, 'clientWidth')
// Leave space to type even when the model name needs the entire toolbar.
// A phone follows focus instead: one row at rest (a long or multiline draft
// shows its start), the editor above the controls while typing.
// A press that starts while the phone editor is focused keeps it expanded
// until the press ends: collapsing on the blur that mousedown causes would
// move what was pressed, and the click would land elsewhere.
const pressing = ref(false)
const press = () => { pressing.value = true }
const release = () => { pressing.value = false }
watch(() => narrow.value && (focused.value || pressing.value), (on, _, cleanup) => {
  if (!on) return release()
  // Capture runs before the default action (the blur). A window blur is
  // listened to without capture, so element blurs do not end the press.
  window.addEventListener('mousedown', press, true)
  for (const name of ['mouseup', 'pointercancel', 'dragend']) window.addEventListener(name, release, true)
  window.addEventListener('blur', release)
  cleanup(() => {
    window.removeEventListener('mousedown', press, true)
    for (const name of ['mouseup', 'pointercancel', 'dragend']) window.removeEventListener(name, release, true)
    window.removeEventListener('blur', release)
  })
})
const expanded = computed(() => narrow.value
  ? focused.value || pressing.value
  : text.value.includes('\n') || lineHeight.value > 24 || (compactWidth.value > 0 && compactWidth.value < 96))
const editorWidth = useSize(area, 'clientWidth')
watch([text, expanded, editorWidth], () => {
  const el = area.value
  if (!el) return
  el.style.height = ''
  if (expanded.value) el.style.height = el.scrollHeight + 'px'
  else if (narrow.value) el.scrollTop = 0
}, { flush: 'post' })

// Collapsing on blur would move a control between press and click: on a
// phone, keep the editor focused while a control in the box is pressed.
function holdFocus(e: MouseEvent) {
  if (narrow.value && focused.value && (e.target as Element | null)?.closest?.('button')) e.preventDefault()
}

// ---- focus ----

watch(
  () => props.tab?.id,
  () =>
    nextTick(() => {
      if (!narrow.value && window.matchMedia?.('(pointer: fine)').matches) area.value?.focus()
      syncCaret()
    }),
  { immediate: true },
)
// session.editor and Take back put text in the box (the store sets the draft); focus it.
watch(
  () => ui.inputFocus,
  () => setCaret(text.value.length),
)
watch(
  () => composer.panelTab,
  (now, before) => {
    if (!now && before && before === props.tab?.id) area.value?.focus()
  },
)

// ---- sending ----

async function send(next = false) {
  const tab = props.tab
  if (!tab || readOnly.value) return
  const value = text.value
  const command = /^\/(\S+)/.exec(value.trimStart())?.[1]
  if (command?.startsWith(pluginPrefix)) return runPlugin(tab, value, command)
  // Mogu's own commands send nothing, so they also run while a message is
  // still on its way (for instance one waiting for a dialog's answer).
  if (runCommand(value, tab)) {
    if (props.tab?.id === tab.id && text.value === value) setDraft(tab.id, '')
    return
  }
  if (command && isPluginCommand(command)) {
    if (findCommand(command)) {
      toast('warning', t('Client command unavailable; qualify the plugin as /id.' + command, '内置命令不可用，插件请使用 /id.' + command))
      return
    }
    return runPlugin(tab, value, command)
  }
  if (!canSend.value) return
  await submit(tab, value, next)
}

function stop() {
  if (props.tab) void abort(props.tab.id)
}

function insertNewline(el: HTMLTextAreaElement) {
  const s = el.selectionStart
  const r = replaceRange(text.value, s, el.selectionEnd, '\n')
  text.value = r.text
  setCaret(r.caret)
}

// ---- input history (as in the TUI) ----

let recall: Recall | null = null
watch([() => props.tab?.id, () => bindingKey(props.tab)], () => (recall = null))

function recallInput(tab: Tab, delta: -1 | 1): boolean {
  const next = recallStep(tab.snapshot?.items, recall, text.value, delta)
  if (!next) return false
  recall = next.index === 0 ? null : next
  const value = next.entries[next.index]
  if (value !== text.value) {
    // Don't let a recalled /command or @file open a completion list.
    dismissed.value = value
    text.value = value
    setCaret(value.length)
  }
  return true
}

function onKey(e: KeyboardEvent) {
  if (e.isComposing || composing.value || e.keyCode === 229) return
  const plain = !e.shiftKey && !e.altKey && !e.metaKey
  const enter = e.key === 'Enter' && plain && !e.ctrlKey
  if (showList.value) {
    const n = items.value.length
    const step = listStep(e, true)
    if (step && n) {
      e.preventDefault()
      selected.value = (selected.value + step + n) % n
      return
    }
    if (e.key === 'Escape') {
      e.preventDefault()
      dismissed.value = text.value
      return
    }
    const item = items.value[selected.value] ?? items.value[0]
    if (item && (e.key === 'Tab' || enter)) {
      // For a typed plugin alias, Enter must resolve (or reject) that name,
      // not accept the first fuzzy match when the alias is ambiguous or gone.
      // A highlight the user moved to another item is still accepted.
      const name = slash.value
      const exact = kind.value === 'slash' && (
        (item.runnable && item.label === text.value.trim()) ||
        (selected.value === 0 && name && !name.startsWith(pluginPrefix) && isPluginCommand(name) && !findCommand(name))
      )
      if (e.key === 'Tab' || !exact) {
        e.preventDefault()
        return accept(item)
      }
    }
  }
  const arrow = e.key === 'ArrowUp' ? -1 : e.key === 'ArrowDown' ? 1 : 0
  if (arrow && plain && !e.ctrlKey && !showList.value && props.tab && recallInput(props.tab, arrow)) return e.preventDefault()
  // Leave newlines to the textarea so selection replacement and undo work.
  if (enter && ui.enterNewline) return
  if (e.key === 'Enter' && e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && busy.value && routed()) void send(true)
  else if (enter) void send()
  else if (e.key === 'j' && e.ctrlKey && plain) insertNewline(e.target as HTMLTextAreaElement)
  else if (e.key === 'ArrowUp' && e.altKey && queue.value.length && props.tab) void takeBackQueued(props.tab)
  else if (e.key === 'Escape' && props.tab && composer.panelTab === props.tab.id) composer.panelTab = ''
  else if (e.key === 'Escape' && busy.value) stop()
  else return
  e.preventDefault()
}

// ---- images ----

// Keep paste order, but never let an old read recreate a closed or replaced draft.
let adding = Promise.resolve()
function addFiles(list: File[]) {
  const tab = props.tab
  if (!tab || readOnly.value || !list.length) return
  const key = attachmentKey(tab)
  const run = adding.then(() => addImages(tab, key, list))
  adding = run.catch(() => {})
  return run
}
async function addImages(tab: Tab, key: string, list: File[]) {
  const current = () => getTab(tab.id) === tab && attachmentKey(tab) === key
  if (!current()) return
  for (const f of list) {
    const r = await readImage(f, 0)
    if (!current()) return
    if (!r.ok) {
      if (r.reason === 'size') return warnImageLimit()
      if (r.reason === 'type') toast('warning', t('Only PNG, JPEG, GIF and WebP images can be attached', '只能附加 PNG、JPEG、GIF 或 WebP 图片'))
      else toast('error', t('Cannot read the image', '无法读取图片'))
      continue
    }
    // Queue returns and removals can change the available space during the read.
    const cur = attachmentsOf(tab.id)
    if (totalBytes(cur) + r.attachment.size > MAX_IMAGE_BYTES) return warnImageLimit()
    updateImages(tab, [...cur, r.attachment])
  }
}

function onTransfer(e: ClipboardEvent | DragEvent) {
  if (e.type === 'drop') dragging.value = false
  const list = imageFiles('clipboardData' in e ? e.clipboardData : e.dataTransfer)
  if (!list.length) return
  e.preventDefault()
  void addFiles(list)
}
function onDragOver(e: DragEvent) {
  if (readOnly.value || !props.tab) return
  if (Array.from(e.dataTransfer?.items ?? []).some((i) => i.kind === 'file')) {
    e.preventDefault()
    dragging.value = true
  }
}
function pickFiles(e: Event) {
  const input = e.target as HTMLInputElement
  void addFiles(Array.from(input.files ?? []))
  input.value = ''
}
function removeImage(id: string) {
  const tab = props.tab
  if (!tab) return
  updateImages(tab, attachmentsOf(tab.id).filter((a) => a.id !== id))
}
function size(n: number) {
  return n >= 1024 * 1024 ? (n / 1024 / 1024).toFixed(1) + ' MiB' : Math.max(1, Math.round(n / 1024)) + ' KiB'
}

const placeholder = computed(() => {
  if (readOnly.value) {
    const owner = oneLine(meta.value?.owner)
    return owner ? t(`Read-only (${owner})`, `只读（${owner}）`) : t('Read-only', '只读')
  }
  if (narrow.value) return t('Send a message', '发送消息')
  if (intent.value === 'steer') return t('Steer the running task…', '引导正在运行的任务…')
  if (intent.value) return t('Queue a message…', '排队一条消息…')
  return t('Send a message', '发送消息')
})
const sendTitle = computed(() => {
  const enter = ui.enterNewline ? '' : ' (Enter)'
  switch (narrow.value && intent.value ? undefined : intent.value) {
    case 'steer': return t('Steer the active turn' + enter, '引导当前轮次' + enter)
    case 'next': return t('Queue for the next turn' + enter, '排到下一轮' + enter)
    case 'followUp': return t('Send as a follow-up' + enter, '作为后续消息发送' + enter)
    case null: return t('No input intent available', '当前不能提交输入')
  }
  return ui.enterNewline ? t('Send', '发送') : t('Send (Enter)', '发送（Enter）')
})
// Only while a plain send would steer and the daemon also offers the next
// turn; not for commands, which never queue.
const offerNext = computed(() => !narrow.value && canSend.value && !/^\/\S/.test(text.value.trimStart()) && nextTurnChoice(props.tab))
const accept_ = IMAGE_TYPES.join(',')
const maxMiB = MAX_IMAGE_BYTES / 1024 / 1024
</script>

<template>
  <div class="shrink-0 pt-1" :class="narrow ? 'pb-2' : 'pb-4'" data-testid="composer">
    <div :class="COLUMN_CLASS">
    <div class="relative" data-testid="composer-column">
      <!-- completion -->
      <div
        v-if="showList"
        class="absolute bottom-full left-0 right-0 z-20 mb-2 overflow-hidden rounded-card border border-line bg-elevated shadow-pop"
        data-testid="completion"
        :data-kind="kind"
      >
        <div role="listbox" class="max-h-[min(18rem,calc(var(--mg-viewport-height)*0.35))] overflow-y-auto overscroll-contain py-1">
          <div v-if="kind === 'file' && files.waiting && !items.length" class="flex items-center gap-2 px-3 py-2 text-ui text-dim">
            <Spinner />
            {{ t('Searching files…', '正在搜索文件…') }}
          </div>
          <div
            v-for="(item, i) in items"
            :key="item.label + i"
            role="option"
            :aria-selected="i === selected"
            :data-label="item.label"
            class="mx-1 flex cursor-pointer items-baseline gap-2 rounded-control px-2.5 py-1.5 text-ui max-md:py-2.5"
            :class="i === selected ? 'bg-selected text-selected-fg' : 'hover:bg-hover'"
            @mouseenter="selected = i"
            @mousedown.prevent="accept(item)"
          >
            <span class="shrink-0 font-mono text-mono" :class="i === selected ? 'font-medium' : 'text-fg'">{{ item.label }}</span>
            <span class="min-w-0 flex-1 truncate text-meta text-muted">{{ item.detail }}</span>
            <span
              v-if="item.source"
              class="shrink-0 rounded-control px-1.5 font-mono text-caption"
              :class="item.source === 'mogu' ? 'bg-accent-soft text-accent' : 'bg-hover text-dim'"
              >{{ item.source }}</span
            >
          </div>
        </div>
        <div class="hidden border-t border-line px-3 py-1 text-caption text-dim sm:block">
          {{ t('↑↓ select · Tab or Enter insert · Esc close', '↑↓ 选择 · Tab 或 Enter 插入 · Esc 关闭') }}
        </div>
      </div>

      <div
        class="rounded-composer border bg-surface shadow-soft transition-colors"
        :class="[readOnly && 'opacity-70', dragging ? 'border-accent' : 'border-line focus-within:border-focus/60']"
        data-testid="composer-box"
        @dragover="onDragOver"
        @dragleave="dragging = false"
        @drop="onTransfer"
        @mousedown="holdFocus"
      >
        <!-- attachments -->
        <div v-if="attachments.length" class="flex w-full gap-2 px-3" :class="narrow ? 'overflow-x-auto overscroll-x-contain pt-2.5' : 'flex-wrap pt-3'" data-testid="attachments">
          <div v-for="a in attachments" :key="a.id" class="group relative shrink-0 overflow-hidden rounded-control border border-line bg-panel" :title="a.name + ' · ' + size(a.size)">
            <img :src="dataURL(a)" :alt="a.name" class="h-16 w-16 object-cover" draggable="false" />
            <IconButton
              icon="x" :size="11" :stroke="2.4"
              class="absolute right-0.5 top-0.5 flex h-5 w-5 items-center justify-center rounded-full bg-fg/80 text-bg opacity-90 hover:opacity-100 max-md:h-7 max-md:w-7"
              :title="t('Remove', '移除')"
              :aria-label="t('Remove image', '移除图片')"
              data-testid="remove-image" @click="removeImage(a.id)"
            />
          </div>
        </div>

        <div
          class="grid items-center gap-x-1 px-1 py-0.5 md:py-1.5 md:pr-2"
          :class="narrow && !expanded
            ? busy ? 'grid-cols-[auto_minmax(56px,1fr)_minmax(0,max-content)_auto]' : 'grid-cols-[auto_minmax(96px,1fr)_minmax(0,max-content)_auto]'
            : 'grid-cols-[auto_minmax(0,1fr)_minmax(0,max-content)_auto]'"
        >
          <div aria-hidden="true" class="invisible col-start-2 row-start-2 h-0 overflow-hidden">
            <div ref="lineProbe" class="max-h-[48px] whitespace-pre-wrap wrap-anywhere pr-2 text-body leading-[24px] max-md:text-[16px]">{{ text.includes('\n') ? '' : text }}</div>
          </div>
          <IconButton
            :class="controlSize"
            icon="image" :size="narrow ? 14 : 16" :disabled="!tab || readOnly"
            class="col-start-1 row-start-2 flex items-center justify-center rounded-full text-dim hover:bg-hover hover:text-fg"
            :title="t(`Attach images (PNG, JPEG, GIF, WebP · ${maxMiB} MiB in total)`, `附加图片（PNG、JPEG、GIF、WebP · 共 ${maxMiB} MiB）`)"
            :aria-label="t('Attach images', '附加图片')"
            data-testid="attach" @click="fileInput?.click()"
          />
          <input ref="fileInput" type="file" class="hidden" multiple :accept="accept_" data-testid="file-input" @change="pickFiles" />
          <!-- Borders, not padding, frame the one-row phone editor: a scrolled
               draft never shows its next line in the padding. -->
          <textarea
            ref="area"
            v-model="text"
            rows="1"
            :disabled="!tab || readOnly"
            :placeholder="placeholder"
            spellcheck="false"
            :enterkeyhint="ui.enterNewline ? 'enter' : 'send'"
            class="w-full min-w-0 resize-none overflow-y-auto overscroll-contain bg-transparent pr-2 text-body leading-[24px] outline-none placeholder:whitespace-nowrap placeholder:text-dim max-md:text-[16px]"
            :class="expanded
              ? 'col-span-full row-start-1 my-1 max-h-[min(12rem,calc(var(--mg-viewport-height)*0.3))] pt-1 pl-2.5 max-md:pl-[15px]'
              : 'col-start-2 row-start-2 h-8 py-1 max-md:h-10 max-md:border-y-8 max-md:border-transparent max-md:py-0'"
            data-testid="composer-input"
            @focus="focused = true"
            @blur="focused = false"
            @keydown="onKey"
            @keyup="syncCaret"
            @click="syncCaret"
            @input="syncCaret"
            @select="syncCaret"
            @paste="onTransfer"
            @compositionstart="composing = true"
            @compositionend="composing = false"
          />
          <ModelControls :tab="tab" :compact="narrow && !expanded" :tight="busy" />
          <!-- The phone buttons already have 3px transparent edges on each side. -->
          <div class="col-start-4 row-start-2 flex items-center max-md:-ml-1 md:gap-1">
            <button
              v-if="busy"
              class="flex shrink-0 items-center justify-center transition-colors"
              :class="[controlSize, narrow ? 'mg-control-glass bg-danger/15 text-danger hover:bg-danger/25' : 'rounded-full bg-fg/85 text-bg hover:bg-fg']"
              data-testid="stop"
              :title="t('Stop the run (Esc)', '中止运行（Esc）')"
              :aria-label="t('Stop the run', '中止运行')"
              @click="stop"
            >
              <span class="size-2.5 rounded-[3px] bg-current" aria-hidden="true" />
            </button>
            <button
              class="flex shrink-0 items-center justify-center transition-opacity"
              :class="[
                controlSize,
                narrow ? 'mg-control-glass bg-accent/90 text-on-accent enabled:hover:bg-accent disabled:bg-accent/25 disabled:text-accent disabled:opacity-85'
                  : ['rounded-full hover:opacity-90', tab?.sending ? 'bg-accent-soft' : 'bg-accent text-on-accent'],
              ]"
              :disabled="!canSend"
              :title="sendTitle"
              :aria-label="t('Send', '发送')"
              data-testid="send"
              @click="send()"
            >
              <Spinner v-if="tab?.sending" />
              <Icon v-else name="send" :size="16" :stroke="2.2" class="max-md:-rotate-90" />
            </button>
          </div>
        </div>
      </div>
      <div v-if="offerNext" class="flex justify-end pt-1">
        <button
          type="button"
          class="flex min-h-7 items-center gap-1 rounded-full px-3 text-meta text-muted hover:bg-hover hover:text-fg max-md:min-h-9"
          :title="t('Queue for the next turn (Alt+Enter)', '排到下一轮（Alt+Enter）')"
          data-testid="send-next"
          @click="send(true)"
        >
          <Icon name="send" :size="12" :stroke="2.2" />
          {{ t('Next turn', '下一轮') }}
        </button>
      </div>
      <RouteStatus v-if="tab && routed()" :tab="tab" />
      <StatusBar v-if="!narrow" :tab="tab" />
    </div>
    </div>
  </div>
</template>
