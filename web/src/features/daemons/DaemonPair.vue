<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { DEFAULT_URL, connection, normalizeURL } from '@/stores/connection'
import { addPairedDaemon, daemons, insecureHelp, profileById, profileByURL, profileLabel, switchTo } from '@/stores/daemons'
import { PIN_RE, isPlainRemoteURL } from '@/protocol/auth'
import { PairError, defaultLabel, isPairable, pairDaemon, parsePairLink, type PairFailure } from '@/lib/pairing'
import { hostPort } from '@/lib/daemonurl'
import { t } from '@/lib/i18n'
import { Button, Icon, Spinner } from '@/ui'
import PairScanner from './PairScanner.vue'

/**
 * Pair this browser with a daemon (protocol/auth.ts). The daemon host runs
 * `mogud --pair`, which shows a seven-digit PIN, a link and a QR code. Here:
 * the address (or the link, which also fills in the PIN), the PIN, a name for
 * this device shown to the host, and whether to remember the credential.
 * Pairing opens its own short socket; both sides then show the same check
 * code, and only after the host approves it does this browser get its
 * device credential. The daemon is then saved; nothing switches by itself.
 * A link (opened page, paste or scan) only fills in the form: the user
 * confirms the target by pressing "Pair".
 */
const props = defineProps<{ id?: string; inline?: boolean }>()
const emit = defineEmits<{ cancel: []; done: [id: string] }>()

const profile = computed(() => (props.id ? profileById(props.id) : undefined))
const address = ref(profile.value?.url ?? (daemons.profiles.length ? '' : DEFAULT_URL))
const pin = ref('')
const label = ref(defaultLabel())
const remember = ref(false)
const fromLink = ref(false)
const stage = ref<'form' | 'scan' | 'waiting' | 'done'>('form')
const check = ref('')
const expiresAt = ref(0)
const now = ref(Date.now())
const error = ref('')
const pairedId = ref('')
const first = ref<HTMLInputElement | null>(null)
const pinField = ref<HTMLInputElement | null>(null)
let attempt = 0
let abort: AbortController | null = null
let tick: ReturnType<typeof setInterval> | undefined

/** take fills the form from a pairing link (never connects). */
function take(text: string): boolean {
  const r = parsePairLink(text)
  if (!r || (!r.daemon && !r.pin)) return false
  if (r.daemon) {
    address.value = r.daemon
    fromLink.value = true
  }
  if (r.pin) pin.value = r.pin
  return true
}

onMounted(async () => {
  const link = daemons.pairLink
  daemons.pairLink = null
  if (link) {
    if (link.daemon) {
      address.value = link.daemon
      fromLink.value = true
    }
    pin.value = link.pin
  }
  await nextTick()
  ;(address.value && !pin.value ? pinField.value : first.value)?.focus()
})

onBeforeUnmount(() => {
  attempt++
  abort?.abort()
  clearInterval(tick)
  pin.value = ''
})

// A pasted link in either field is split into address and PIN.
watch(address, (v) => {
  if (/[#?]/.test(v) || /^https?:\/\/[^/]*\/.*#/i.test(v)) take(v)
})
watch(pin, (v) => {
  if (v.length > 7 && /[:/#]/.test(v)) {
    if (!take(v)) pin.value = ''
  }
})

const target = computed(() => {
  try {
    return normalizeURL(address.value)
  } catch {
    return ''
  }
})
/** Plain ws:// to another computer: allowed (not from https://), but not encrypted. */
const plain = computed(() => !!target.value && isPlainRemoteURL(target.value))
const remaining = computed(() => Math.max(0, Math.round((expiresAt.value - now.value) / 1000)))
const title = computed(() => {
  if (profile.value) return t('Pair again: ', '重新配对：') + profileLabel(profile.value)
  return daemons.profiles.length ? t('Add a daemon', '添加 daemon') : t('Pair with a daemon', '配对 daemon')
})
const canCancel = computed(() => !props.inline || daemons.profiles.length > 0)
const connected = computed(() => connection.state === 'open' || connection.state === 'reconnecting')

function failText(r: PairFailure): string {
  switch (r) {
    case 'insecure':
      return insecureHelp(target.value)
    case 'input':
      return t('Enter the seven-digit PIN shown by mogud --pair.', '请输入 mogud --pair 显示的 7 位 PIN。')
    case 'unreachable':
      return t(
        'Cannot reach the pairing port. Check that mogud is running, the address is right and mogud --pair is waiting on the daemon host.',
        '连不上配对端口。请确认 mogud 正在运行、地址正确，且 daemon 主机上的 mogud --pair 正在等待。',
      )
    case 'rejected':
      return t('The PIN is wrong or expired, or the host cancelled. Run mogud --pair again on the daemon host.', 'PIN 错误或已过期，或宿主已取消。请在 daemon 主机上重新运行 mogud --pair。')
    case 'protocol':
      return t('The daemon answered unexpectedly. Update Mogu Web or mogud.', 'daemon 的应答无效，请更新 Mogu Web 或 mogud。')
    case 'timeout':
      return t('Pairing timed out: the host did not approve in time.', '配对超时：宿主未在有效期内确认。')
    default:
      return ''
  }
}

async function submit() {
  if (stage.value !== 'form') return
  error.value = ''
  const url = target.value
  if (!url) {
    error.value = t(
      'Enter a ws:// or wss:// address, or the pairing link.',
      '请输入 ws:// 或 wss:// 地址，或配对链接。',
    )
    return
  }
  if (!isPairable(url)) {
    error.value = insecureHelp(url)
    return
  }
  const code = pin.value.trim()
  if (!PIN_RE.test(code)) {
    error.value = failText('input')
    pinField.value?.focus()
    return
  }
  const mine = ++attempt
  abort = new AbortController()
  check.value = ''
  stage.value = 'waiting'
  now.value = Date.now()
  clearInterval(tick)
  tick = setInterval(() => (now.value = Date.now()), 1000)
  try {
    const res = await pairDaemon({
      url,
      pin: code,
      label: label.value,
      signal: abort.signal,
      onPending: (c, exp) => {
        if (mine !== attempt) return
        check.value = c
        expiresAt.value = exp
      },
    })
    if (mine !== attempt) return
    const p = addPairedDaemon({ url, credential: res.credential, deviceId: res.deviceId, remember: remember.value })
    pairedId.value = p.id
    stage.value = 'done'
  } catch (e) {
    if (mine !== attempt) return
    const r = e instanceof PairError ? e.reason : 'unreachable'
    error.value = failText(r)
    stage.value = 'form'
  } finally {
    if (mine === attempt) {
      clearInterval(tick)
      abort = null
      pin.value = ''
      check.value = ''
    }
  }
}

function stopWaiting() {
  attempt++
  abort?.abort()
  abort = null
  clearInterval(tick)
  check.value = ''
  stage.value = 'form'
}

function cancel() {
  stopWaiting()
  pin.value = ''
  emit('cancel')
}

function onEsc(e: KeyboardEvent) {
  e.stopPropagation()
  e.preventDefault()
  if (stage.value === 'waiting') return stopWaiting()
  if (stage.value === 'scan') return (stage.value = 'form')
  if (stage.value === 'done') return emit('done', pairedId.value)
  if (canCancel.value) cancel()
}

function scanned(text: string) {
  stage.value = 'form'
  if (!take(text) || !parsePairLink(text)?.daemon) error.value = t('That is not a Mogu pairing code.', '这不是 Mogu 的配对二维码。')
  else error.value = ''
}

async function connectNow() {
  const id = pairedId.value
  emit('done', id)
  try {
    await switchTo(id)
  } catch {
    /* the connect screen shows daemons.failure */
  }
}

const existing = computed(() => (target.value && !props.id ? profileByURL(target.value) : undefined))
</script>

<template>
  <form class="space-y-3" data-testid="daemon-pair" :data-stage="stage" @submit.prevent="submit" @keydown.esc="onEsc">
    <div class="flex items-center gap-2">
      <button
        v-if="canCancel && stage !== 'done'"
        type="button"
        class="-ml-1 flex h-7 w-7 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg"
        :aria-label="t('Back', '返回')"
        data-testid="daemon-form-back"
        @click="cancel"
      >
        <Icon name="back" :size="14" />
      </button>
      <h3 class="min-w-0 truncate text-sm font-semibold">{{ title }}</h3>
    </div>

    <!-- scanning -->
    <PairScanner v-if="stage === 'scan'" @result="scanned" @cancel="stage = 'form'" />

    <!-- waiting for the host -->
    <div v-else-if="stage === 'waiting'" class="space-y-3" data-testid="pair-waiting">
      <template v-if="check">
        <p class="text-[13px] text-muted">
          {{ t('On the daemon host, check that mogud --pair shows the same code, then approve it there:', '请在 daemon 主机上核对 mogud --pair 显示的校验码是否一致，并在那里确认：') }}
        </p>
        <div class="rounded-lg bg-hover py-3 text-center font-mono text-2xl font-semibold tracking-[0.3em]" data-testid="pair-check">{{ check }}</div>
        <p class="text-center text-xs tabular-nums text-dim" data-testid="pair-remaining">
          {{ hostPort(target) }} · {{ t('expires in ', '剩余 ') + remaining + t(' s', ' 秒') }}
        </p>
      </template>
      <p v-else class="flex items-center gap-2 text-[13px] text-muted"><Spinner /> {{ t('Sending the PIN…', '正在发送 PIN…') }}</p>
      <div class="flex justify-end">
        <Button size="sm" variant="ghost" data-testid="pair-cancel" @click="stopWaiting">{{ t('Cancel', '取消') }}</Button>
      </div>
    </div>

    <!-- paired -->
    <div v-else-if="stage === 'done'" class="space-y-3" data-testid="pair-done">
      <p class="flex items-center gap-2 text-[13px] text-success"><Icon name="check" /> {{ t('Paired. The daemon is saved in the list.', '配对成功，daemon 已保存到列表。') }}</p>
      <div class="flex justify-end gap-2">
        <Button size="sm" variant="ghost" data-testid="pair-finish" @click="emit('done', pairedId)">{{ t('Done', '完成') }}</Button>
        <Button size="sm" :variant="connected ? 'secondary' : 'primary'" data-testid="pair-connect" @click="connectNow">
          {{ connected ? t('Switch to it', '切换到它') : t('Connect', '连接') }}
        </Button>
      </div>
    </div>

    <!-- the form -->
    <template v-else>
      <div v-if="daemons.legacyLink" class="rounded-lg bg-warning-soft px-3 py-2 text-[13px] text-warning" data-testid="pair-legacy-link">
        {{ t('Links with a token are no longer accepted; it was not used. Pair with mogud --pair instead.', '已不再接受带 token 的链接，其中的 token 未被使用。请改用 mogud --pair 配对。') }}
      </div>
      <label class="block">
        <span class="mb-1 block text-xs font-medium text-muted">{{ t('Address or pairing link', '地址或配对链接') }}</span>
        <input
          ref="first"
          v-model="address"
          name="url"
          data-testid="connect-url"
          autocomplete="off"
          spellcheck="false"
          :readonly="!!props.id"
          class="h-9 w-full rounded-lg border border-line bg-bg px-3 font-mono text-[13px] outline-none focus:border-accent read-only:text-muted"
          :placeholder="DEFAULT_URL"
        />
      </label>
      <p v-if="fromLink && target" class="rounded-lg bg-warning-soft px-3 py-2 text-[13px] text-warning" data-testid="pair-confirm-target">
        {{ t('From a pairing link: pair only if ', '来自配对链接：仅当 ') }}<span class="font-mono">{{ hostPort(target) }}</span>{{ t(' is your own daemon.', ' 是你自己的 daemon 时才配对。') }}
      </p>
      <p v-if="plain" class="text-xs text-dim" data-testid="pair-plain-warning">
        {{ t('Plain ws:// is not encrypted: use it only on a trusted network.', '明文连接（ws:// 不加密）：仅在可信网络使用。') }}
      </p>
      <p v-if="existing && !(fromLink && target)" class="text-xs text-dim">{{ t('Already saved as ', '已保存为 ') + profileLabel(existing) + t('; pairing replaces its credential.', '，配对将替换它的凭据。') }}</p>
      <label class="block">
        <span class="mb-1 block text-xs font-medium text-muted">PIN</span>
        <input
          ref="pinField"
          v-model="pin"
          name="pairing-pin"
          data-testid="pair-pin"
          type="password"
          inputmode="numeric"
          autocomplete="off"
          spellcheck="false"
          maxlength="2048"
          class="h-9 w-full rounded-lg border border-line bg-bg px-3 font-mono text-[13px] tracking-widest outline-none focus:border-accent"
          :placeholder="t('7 digits from mogud --pair', 'mogud --pair 显示的 7 位数字')"
        />
      </label>
      <label class="block">
        <span class="mb-1 block text-xs font-medium text-muted">{{ t('This device\'s name (optional)', '本设备名称（可选）') }}</span>
        <input
          v-model="label"
          name="device-label"
          data-testid="pair-label"
          autocomplete="off"
          spellcheck="false"
          maxlength="64"
          class="h-9 w-full rounded-lg border border-line bg-bg px-3 text-[13px] outline-none focus:border-accent"
        />
      </label>
      <label class="flex items-center gap-2 text-[13px] text-muted">
        <input v-model="remember" type="checkbox" data-testid="connect-remember" class="accent-[var(--mg-accent)]" />
        {{ t('Remember the pairing on this browser', '在此浏览器中记住配对') }}
      </label>
      <div v-if="error" class="flex gap-2 rounded-lg bg-danger-soft px-3 py-2 text-[13px] text-danger" role="alert" data-testid="connect-error">
        <Icon name="alert" class="mt-0.5 shrink-0" />
        <span class="min-w-0">{{ error }}</span>
      </div>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <Button size="sm" variant="ghost" data-testid="pair-scan" @click="(error = ''), (stage = 'scan')">{{ t('Scan QR code', '扫码配对') }}</Button>
        <Button type="submit" variant="primary" size="sm" data-testid="connect-submit">{{ t('Pair', '配对') }}</Button>
      </div>
    </template>
  </form>
</template>
