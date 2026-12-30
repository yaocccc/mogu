<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { t } from '@/lib/i18n'
import { androidApp, scanPairCode } from '@/lib/android'
import { Button, Spinner } from '@/ui'

/**
 * Scans the pairing QR code shown by `mogud --pair` with the back camera,
 * on this device only: frames are decoded by the browser's BarcodeDetector
 * and never leave the page. The camera is stopped as soon as a code is read,
 * on cancel and when this closes. Without a camera or BarcodeDetector it
 * explains the alternatives (the phone's camera app opens the https link of
 * the QR code; or paste the link).
 */
const emit = defineEmits<{ result: [text: string]; cancel: [] }>()

interface Detector {
  detect(source: CanvasImageSource): Promise<Array<{ rawValue?: string }>>
}
type DetectorCtor = new (opts: { formats: string[] }) => Detector

const video = ref<HTMLVideoElement | null>(null)
const state = ref<'starting' | 'scanning' | 'unsupported' | 'denied'>('starting')
let stream: MediaStream | null = null
let timer: ReturnType<typeof setTimeout> | undefined
let stopped = false

function stop() {
  stopped = true
  clearTimeout(timer)
  for (const track of stream?.getTracks() ?? []) track.stop()
  stream = null
  if (video.value) video.value.srcObject = null
}

async function start() {
  if (androidApp) {
    try {
      const text = await scanPairCode(t('Scan the QR code shown by mogud --pair.', '请扫描 mogud --pair 显示的二维码。'))
      if (stopped) return
      stop()
      if (text) emit('result', text)
      else emit('cancel')
    } catch {
      if (!stopped) state.value = 'denied'
    }
    return
  }
  const Ctor = (globalThis as { BarcodeDetector?: DetectorCtor }).BarcodeDetector
  const media = typeof navigator === 'undefined' ? undefined : navigator.mediaDevices
  if (!Ctor || !media?.getUserMedia) {
    state.value = 'unsupported'
    return
  }
  let detector: Detector
  try {
    detector = new Ctor({ formats: ['qr_code'] })
  } catch {
    state.value = 'unsupported'
    return
  }
  try {
    const s = await media.getUserMedia({ video: { facingMode: 'environment' }, audio: false })
    if (stopped) {
      for (const track of s.getTracks()) track.stop()
      return
    }
    stream = s
  } catch {
    state.value = 'denied'
    return
  }
  const v = video.value
  if (!v) return stop()
  v.srcObject = stream
  try {
    await v.play()
  } catch {
    /* muted inline video plays on all supported browsers; detection retries */
  }
  state.value = 'scanning'
  const tick = async () => {
    if (stopped || !video.value) return
    try {
      if (video.value.readyState >= 2) {
        for (const code of await detector.detect(video.value)) {
          if (code.rawValue && !stopped) {
            const text = code.rawValue
            stop()
            emit('result', text)
            return
          }
        }
      }
    } catch {
      /* a frame that cannot be read: try the next */
    }
    if (!stopped) timer = setTimeout(tick, 250)
  }
  void tick()
}

function cancel() {
  stop()
  emit('cancel')
}

onMounted(() => void start())
onBeforeUnmount(stop)
</script>

<template>
  <div class="space-y-2" data-testid="pair-scanner" :data-state="state">
    <div v-if="state === 'starting' || state === 'scanning'" class="relative overflow-hidden rounded-lg bg-black">
      <video ref="video" class="aspect-square w-full object-cover" muted playsinline autoplay />
      <div v-if="state === 'starting'" class="absolute inset-0 flex items-center justify-center gap-2 text-sm text-white/80"><Spinner /> {{ t('Opening the camera…', '正在打开摄像头…') }}</div>
    </div>
    <p v-if="state === 'scanning'" class="text-[13px] text-muted">{{ t('Point the camera at the QR code shown by mogud --pair.', '将摄像头对准 mogud --pair 显示的二维码。') }}</p>
    <p v-else-if="state === 'unsupported' || state === 'denied'" class="rounded-lg bg-warning-soft px-3 py-2 text-[13px] text-warning" role="alert" data-testid="pair-scanner-unavailable">
      {{
        state === 'denied'
          ? t('The camera is not available to this page.', '此页面无法使用摄像头。')
          : t('This browser cannot read QR codes here.', '此浏览器无法在这里识别二维码。')
      }}
      {{
        androidApp ? t('Close the scanner and paste the pairing link instead.', '请关闭相机，改为粘贴配对链接。') : t(
          'Scan the code with the phone\'s camera app to open its https link, or paste the pairing link below.',
          '请用手机系统相机扫描二维码打开其中的 https 链接，或在下方粘贴配对链接。',
        )
      }}
    </p>
    <div class="flex justify-end">
      <Button size="sm" variant="ghost" data-testid="pair-scanner-cancel" @click="cancel">{{ t('Close camera', '关闭摄像头') }}</Button>
    </div>
  </div>
</template>
