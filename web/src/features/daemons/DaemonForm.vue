<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { DEFAULT_URL, normalizeURL } from '@/stores/connection'
import {
  addProfile,
  checkDaemon,
  daemons,
  hasToken,
  profileById,
  profileByURL,
  profileLabel,
  statusHelp,
  statusText,
  switchTo,
  tokenOf,
  updateProfile,
  type DaemonStatus,
} from '@/stores/daemons'
import { errorMessage } from '@/protocol/errors'
import { t } from '@/lib/i18n'
import { Button, Icon, Spinner } from '@/ui'

/**
 * Add a daemon, edit one, or give one its token. Saving first tries the
 * address (a separate short connection: daemon.info and its protocol); when
 * it answers, the daemon is saved and connected. When it does not, the
 * reason is shown and it can still be saved. Only a new name needs no test.
 */
const props = defineProps<{ mode: 'add' | 'edit' | 'token'; id?: string; inline?: boolean }>()
const emit = defineEmits<{ cancel: []; done: []; show: [id: string] }>()

const profile = computed(() => (props.id ? profileById(props.id) : undefined))
const url = ref(profile.value?.url ?? (daemons.profiles.length ? '' : DEFAULT_URL))
const token = ref('')
const name = ref(profile.value?.name ?? '')
const remember = ref(profile.value?.remember ?? false)
const busy = ref(false)
const failure = ref<{ status: DaemonStatus | ''; text: string } | null>(null)
const duplicate = ref('')
const canSaveAnyway = ref(false)
const first = ref<HTMLInputElement | null>(null)
const tokenField = ref<HTMLInputElement | null>(null)

const saved = computed(() => !!props.id && hasToken(props.id))
const title = computed(() => {
  if (props.mode === 'add') return daemons.profiles.length ? t('Add a daemon', '添加 daemon') : t('Your first daemon', '添加第一个 daemon')
  if (props.mode === 'token') return t('Token for ', '输入 token：') + (profile.value ? profileLabel(profile.value) : '')
  return t('Edit ', '编辑 ') + (profile.value ? profileLabel(profile.value) : '')
})
const submitText = computed(() => (props.mode === 'edit' ? t('Save', '保存') : t('Connect', '连接')))

onMounted(async () => {
  await nextTick()
  ;(props.mode === 'token' ? tokenField.value : first.value)?.focus()
})

function fail(status: DaemonStatus | '', text: string, anyway = true) {
  failure.value = { status, text }
  canSaveAnyway.value = anyway && props.mode !== 'token'
}

/** check validates the form; it returns the normalized address or ''. */
function check(): string {
  failure.value = null
  duplicate.value = ''
  canSaveAnyway.value = false
  let u: string
  try {
    u = normalizeURL(props.mode === 'token' && profile.value ? profile.value.url : url.value)
  } catch {
    fail('', t('Enter a ws:// or wss:// address, or host:port.', '请输入 ws:// 或 wss:// 地址，或 host:port。'), false)
    return ''
  }
  const other = profileByURL(u)
  if (other && other.id !== props.id) {
    duplicate.value = other.id
    fail('', t('This address is already saved as ', '此地址已保存为 ') + profileLabel(other) + '.', false)
    return ''
  }
  return u
}

function persist(u: string, withToken: string): string {
  const input = { url: u, name: name.value, token: withToken || undefined, remember: remember.value }
  if (props.mode === 'add') return addProfile(input).id
  return updateProfile(props.id!, props.mode === 'token' ? { url: u, token: withToken, remember: remember.value } : input).id
}

async function submit() {
  if (busy.value) return
  const u = check()
  if (!u) return
  const id = props.id
  const key = token.value.trim() || (id ? tokenOf(id) : '')
  // Only the name changed: nothing to test, nothing to reconnect.
  if (props.mode === 'edit' && profile.value && u === profile.value.url && !token.value.trim() && remember.value === profile.value.remember) {
    persist(u, '')
    emit('done')
    return
  }
  if (!key) {
    fail('needs-token', t('Enter the token (~/.config/mogu/token on the daemon host).', '请输入 token（daemon 主机上的 ~/.config/mogu/token）。'), true)
    return
  }
  busy.value = true
  try {
    const res = await checkDaemon(u, key, 5000, { live: false })
    if (res.status !== 'online') {
      fail(res.status, statusText(res.status) + ' · ' + statusHelp(res.status))
      return
    }
    const typed = token.value.trim()
    const saved = persist(u, typed)
    token.value = ''
    emit('done')
    try {
      await switchTo(saved, { token: typed || undefined })
    } catch (e) {
      // The connect screen shows daemons.failure.
      void e
    }
  } catch (e) {
    fail('', errorMessage(e))
  } finally {
    busy.value = false
  }
}

const canCancel = computed(() => !props.inline || daemons.profiles.length > 0)
function onEsc(e: KeyboardEvent) {
  if (!canCancel.value) return
  e.preventDefault()
  e.stopPropagation()
  emit('cancel')
}

function saveAnyway() {
  const u = check()
  if (!u) return
  persist(u, token.value.trim())
  token.value = ''
  emit('done')
}
</script>

<template>
  <form class="space-y-3" data-testid="daemon-form" :data-mode="mode" @submit.prevent="submit" @keydown.esc="onEsc">
    <div class="flex items-center gap-2">
      <button
        v-if="canCancel"
        type="button"
        class="-ml-1 flex h-7 w-7 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg"
        :aria-label="t('Back', '返回')"
        data-testid="daemon-form-back"
        @click="emit('cancel')"
      >
        <Icon name="back" :size="14" />
      </button>
      <h3 class="min-w-0 truncate text-sm font-semibold">{{ title }}</h3>
    </div>
    <label v-if="mode !== 'token'" class="block">
      <span class="mb-1 block text-xs font-medium text-muted">{{ t('Address', '地址') }}</span>
      <input
        ref="first"
        v-model="url"
        name="url"
        data-testid="connect-url"
        autocomplete="url"
        spellcheck="false"
        class="h-9 w-full rounded-lg border border-line bg-bg px-3 font-mono text-[13px] outline-none focus:border-accent"
        :placeholder="DEFAULT_URL"
      />
    </label>
    <label class="block">
      <span class="mb-1 block text-xs font-medium text-muted">Token</span>
      <input
        ref="tokenField"
        v-model="token"
        name="token"
        data-testid="connect-token"
        type="password"
        autocomplete="off"
        spellcheck="false"
        class="h-9 w-full rounded-lg border border-line bg-bg px-3 font-mono text-[13px] outline-none focus:border-accent"
        :placeholder="saved ? t('Saved (leave empty to keep it)', '已保存（留空即沿用）') : '~/.config/mogu/token'"
      />
    </label>
    <label v-if="mode !== 'token'" class="block">
      <span class="mb-1 block text-xs font-medium text-muted">{{ t('Name (optional)', '名称（可选）') }}</span>
      <input
        v-model="name"
        name="daemon-name"
        data-testid="connect-name"
        autocomplete="off"
        spellcheck="false"
        maxlength="64"
        class="h-9 w-full rounded-lg border border-line bg-bg px-3 text-[13px] outline-none focus:border-accent"
        :placeholder="t('localhost, or the daemon\'s host name', 'localhost 或 daemon 的主机名')"
      />
    </label>
    <label class="flex items-center gap-2 text-[13px] text-muted">
      <input v-model="remember" type="checkbox" data-testid="connect-remember" class="accent-[var(--mg-accent)]" />
      {{ t('Remember the token on this browser', '在此浏览器中记住 token') }}
    </label>
    <div v-if="failure" class="flex gap-2 rounded-lg bg-danger-soft px-3 py-2 text-[13px] text-danger" role="alert" data-testid="connect-error" :data-status="failure.status">
      <Icon name="alert" class="mt-0.5 shrink-0" />
      <span class="min-w-0">
        {{ failure.text }}
        <button v-if="duplicate" type="button" class="ml-1 underline" data-testid="connect-show-duplicate" @click="emit('show', duplicate)">{{ t('Show it', '查看') }}</button>
      </span>
    </div>
    <div class="flex flex-wrap items-center justify-end gap-2">
      <Button v-if="canSaveAnyway" size="sm" variant="ghost" data-testid="connect-save-anyway" @click="saveAnyway">{{ t('Save anyway', '仍然保存') }}</Button>
      <Button type="submit" variant="primary" size="sm" :disabled="busy" data-testid="connect-submit">
        <Spinner v-if="busy" />
        {{ busy ? t('Connecting…', '正在连接…') : submitText }}
      </Button>
    </div>
  </form>
</template>
