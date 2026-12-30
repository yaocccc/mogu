<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useClock } from '@/ui/timing'
import { androidApp } from '@/lib/android'
import { DEFAULT_URL, hostedURL, tryNormalizeURL } from '@/stores/connection'
import { addPairedDaemon, credentialOf, daemons, insecureHelp, profileById, profileByURL, profileLabel, switchFromUI } from '@/stores/daemons'
import { toast } from '@/stores/ui'
import { PIN_RE, isAllowedDaemonURL, isPlainRemoteURL } from '@/protocol/auth'
import { PairError, defaultLabel, pairDaemon, parsePairLink, type PairFailure, type PairLink } from '@/lib/pairing'
import { hostPort } from '@/lib/daemonurl'
import { messages, t } from '@/lib/i18n'
import { Button, Icon, Spinner } from '@/ui'
import PairScanner from './PairScanner.vue'
import DaemonField from './DaemonField.vue'
import FormHeading from './FormHeading.vue'

/**
 * Pair this browser with a daemon (protocol/auth.ts). The daemon host runs
 * `mogud --pair`, which shows a 43-character PIN (32 random bytes, base64url),
 * a link and a QR code. Here:
 * the address (or the link, which also fills in the PIN), the PIN and a name for
 * this device shown to the host.
 * Pairing opens its own short socket; both sides then show the same check
 * code, and only after the host approves it does this browser get its
 * device credential. Save the pairing and open that workspace immediately.
 * Only a short link opened on the embedded host starts a request directly.
 * Pasted, scanned and explicit targets require confirmation.
 */
const props = defineProps<{ id?: string; inline?: boolean }>()
const emit = defineEmits<{ cancel: [] }>()

const profile = computed(() => (props.id ? profileById(props.id) : undefined))
const address = ref(profile.value?.url ?? (androidApp || daemons.profiles.length ? '' : DEFAULT_URL))
const pin = ref('')
const label = ref(defaultLabel())
const fromLink = ref(false)
const stage = ref<'form' | 'scan' | 'waiting'>('form')
const check = ref('')
const expiresAt = ref(0)
const now = useClock(1000, Date.now, () => stage.value === 'waiting')
const error = ref('')
const first = ref<InstanceType<typeof DaemonField>>()
const pinField = ref<InstanceType<typeof DaemonField>>()
let attempt = 0
let abort: AbortController | null = null

/** take fills the form from a pairing link (never connects). */
function take(link: PairLink | null) {
  if (!link || link === 'invalid' || !link.daemon || (props.id && link.daemon !== address.value)) {
    pin.value = ''
    if (!props.id) address.value = ''
    fromLink.value = false
    error.value = t('Check the pairing link and daemon address.', '请检查配对链接和 daemon 地址。')
    return
  }
  address.value = link.daemon
  fromLink.value = true
  pin.value = link.pin
  error.value = pin.value ? '' : failText('input')
  return link
}

onMounted(async () => {
  const link = daemons.pairLink && take(daemons.pairLink)
  daemons.pairLink = null
  if (link?.short && link.daemon === hostedURL) return submit()
  if (androidApp) return // Keep the keyboard off the scan button on first launch.
  await nextTick()
  ;(address.value && !pin.value ? pinField.value : first.value)?.focus()
})

onBeforeUnmount(() => {
  attempt++
  abort?.abort()
  pin.value = ''
})

// A valid prefix can still grow. Only split a whole paste, or a field the
// user has finished editing. Never normalize a rejected link as a bare URL.
const pendingLink = computed(() => {
  if (/[?#]/.test(address.value)) return address.value
  return pin.value.includes('://') ? pin.value : ''
})
const target = computed(() => pendingLink.value || !address.value.trim() ? '' : tryNormalizeURL(address.value))

function fillLink(text: string) {
  take(parsePairLink(text))
}

function pasteLink(e: ClipboardEvent) {
  const text = e.clipboardData?.getData('text/plain')
  if (!text?.includes('://') || !/[?#]/.test(text)) return
  e.preventDefault()
  fillLink(text)
}

/** ws:// to another computer: the socket is encrypted, but this http:// page itself is not protected. */
const plain = computed(() => !!target.value && isPlainRemoteURL(target.value))
const remaining = computed(() => Math.max(0, Math.round((expiresAt.value - now.value) / 1000)))
const title = computed(() => {
  if (profile.value) return t('Pair again: ', '重新配对：') + profileLabel(profile.value)
  return daemons.profiles.length ? t('Add a daemon', '添加 daemon') : t('Pair with a daemon', '配对 daemon')
})
const canCancel = computed(() => !props.inline || daemons.profiles.length > 0)

const pairMessage = messages({
  input: ['Paste or enter the 43-character PIN shown by mogud --pair.', '请粘贴 mogud --pair 显示的 PIN（43 个字符）。'],
  unreachable: [
    'Cannot reach the pairing port. Check that mogud is running, the address is right and mogud --pair is waiting on the daemon host.',
    '连不上配对端口。请确认 mogud 正在运行、地址正确，且 daemon 主机上的 mogud --pair 正在等待。',
  ],
  rejected: ['The PIN is wrong or expired, or the host cancelled. Run mogud --pair again on the daemon host.', 'PIN 错误或已过期，或宿主已取消。请在 daemon 主机上重新运行 mogud --pair。'],
  protocol: ['The daemon answered unexpectedly. Update Mogu Web or mogud.', 'daemon 的应答无效，请更新 Mogu Web 或 mogud。'],
  timeout: ['Pairing timed out: the host did not approve in time.', '配对超时：宿主未在有效期内确认。'],
})

function failText(r: PairFailure): string {
  return r === 'insecure' ? insecureHelp(target.value) : pairMessage(r) ?? ''
}

async function submit() {
  if (stage.value !== 'form') return
  if (pendingLink.value) return fillLink(pendingLink.value) // confirm the displayed target on the next submit
  error.value = ''
  const url = target.value
  if (!url) {
    error.value = t(
      'Enter a ws:// or wss:// address, or the pairing link.',
      '请输入 ws:// 或 wss:// 地址，或配对链接。',
    )
    return
  }
  if (!isAllowedDaemonURL(url)) {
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
    const p = addPairedDaemon({ url, ...res })
    if (credentialOf(p.id) !== res.credential) {
      error.value = t('Cannot save this pairing. Allow browser storage and pair again.', '无法保存配对。请允许浏览器存储后重新配对。')
      stage.value = 'form'
      return
    }
    await switchFromUI(p.id, true)
    if (!p.remember && daemons.current === p.id) {
      toast('warning', t('Browser storage unavailable. This pairing works only in this tab.', '浏览器无法持久保存配对，仅当前标签页可用。'))
    }
  } catch (e) {
    if (mine !== attempt) return
    const r = e instanceof PairError ? e.reason : 'unreachable'
    error.value = failText(r)
    stage.value = 'form'
  } finally {
    if (mine === attempt) {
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
  if (canCancel.value) cancel()
}

function scanned(text: string) {
  stage.value = 'form'
  fillLink(text)
}

const existing = computed(() => (target.value && !props.id ? profileByURL(target.value) : undefined))
</script>

<template>
  <form class="space-y-3" data-testid="daemon-pair" :data-stage="stage" @submit.prevent="submit" @keydown.esc="onEsc"
    :data-android-back="canCancel || stage !== 'form' ? '' : undefined">
    <FormHeading :title="title" :back="canCancel" @cancel="cancel" />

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

    <!-- the form -->
    <template v-else>
      <DaemonField ref="first" v-model="address" mono name="url" data-testid="connect-url"
        :label="t('Address or pairing link', '地址或配对链接')" :readonly="!!props.id"
        @paste="pasteLink" @keydown.tab="pendingLink && fillLink(pendingLink)"
        class="read-only:text-muted" :placeholder="androidApp ? 'ws://192.168.1.10:8765/ws' : DEFAULT_URL" />
      <p v-if="fromLink && target" class="rounded-lg bg-warning-soft px-3 py-2 text-[13px] text-warning" data-testid="pair-confirm-target">
        {{ t('From a pairing link: pair only if ', '来自配对链接：仅当 ') }}<span class="font-mono">{{ hostPort(target) }}</span>{{ t(' is your own daemon.', ' 是你自己的 daemon 时才配对。') }}
      </p>
      <p v-if="plain && !androidApp" class="text-xs text-dim" data-testid="pair-plain-warning">
        {{ t('The connection is encrypted, but a page served over plain http:// can be altered on the network: use it only on a trusted network.', '连接内容已加密，但通过明文 http:// 加载的页面本身可能在网络中被篡改：仅在可信网络使用。') }}
      </p>
      <p v-if="existing && !(fromLink && target)" class="text-xs text-dim">{{ t('Already saved as ', '已保存为 ') + profileLabel(existing) + t('; pairing replaces its credential.', '，配对将替换它的凭据。') }}</p>
      <DaemonField ref="pinField" v-model="pin" mono name="pairing-pin" label="PIN" data-testid="pair-pin"
        type="password" autocapitalize="off" autocorrect="off" maxlength="2048"
        @paste="pasteLink" @keydown.tab="pendingLink && fillLink(pendingLink)"
        :placeholder="t('43-character PIN from mogud --pair', '粘贴 mogud --pair 显示的 PIN（43 个字符）')" />
      <DaemonField v-model="label" name="device-label" data-testid="pair-label" maxlength="64"
        :label="t('This device\'s name (optional)', '本设备名称（可选）')" />
      <p class="text-xs text-dim">{{ androidApp
        ? t('Pairing saves access on this device.', '配对凭据将保存在此设备上。')
        : t('Pairing saves access in this browser and opens the workspace.', '配对后将在此浏览器保存凭据并进入工作区。') }}</p>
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
