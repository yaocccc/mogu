<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { androidBuild } from '@/lib/android'
import { androidUpdate } from '@/lib/androidUpdate'
import { t } from '@/lib/i18n'
import { isMoguError } from '@/protocol/errors'
import { Codes, Methods, type WebBundle } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { currentProfile, isPaired } from '@/stores/daemons'
import { pinned } from '@/stores/workspace'
import { Button, ConfirmDialog } from '@/ui'

const props = defineProps<{ restoreOnly?: boolean }>()
// A pinned workspace owns its own authenticated client, not the foreground
// chat socket. Its bound call changes on every reconnect.
const source = computed(() => {
  if (props.restoreOnly) return
  const profile = currentProfile()
  const workspace = pinned.value
  if (!profile || profile.url !== (workspace?.url ?? connection.url) || !isPaired(profile.id)) return
  if (workspace) {
    if (workspace.call) return { url: profile.url, id: profile.id, rpc: workspace.call }
  } else if (connection.state === 'open') {
    return { url: profile.url, id: profile.id, rpc: call, generation: connection.generation }
  }
})
const busy = ref(false)
const status = ref('')
const confirm = shallowRef<{ title: string; message: string; confirm: string; run: () => Promise<void> }>()
let closed = false
onBeforeUnmount(() => { closed = true })
watch(source, () => {
  confirm.value = undefined
  status.value = ''
}, { flush: 'sync' })

const digest = /^[a-f0-9]{64}$/
function valid(b: WebBundle) {
  return typeof b?.id === 'string' && digest.test(b.id) && typeof b.sha256 === 'string' && digest.test(b.sha256) &&
    typeof b.build === 'string' && /^[\w. ·+-]{1,96}$/.test(b.build) &&
    Number.isInteger(b.size) && b.size > 0 && b.size <= 4 * 1024 * 1024
}

async function check() {
  const host = source.value
  if (!host || busy.value || !androidUpdate.value) return
  const current = () => !closed && source.value === host && isPaired(host.id)
  busy.value = true
  status.value = t('Checking…', '正在检查…')
  try {
    const info = await host.rpc(Methods.DaemonWebBundle, {})
    if (!current()) return
    if (!valid(info) || info.data !== undefined) throw new Error()
    if (info.bridge !== 1) {
      status.value = t('This Web build needs a different APK.', '此 Web 版本与当前 APK 不兼容。')
      return
    }
    if (info.id === androidBuild) {
      status.value = t('Already using this daemon’s Web build.', '当前 Web 与该 daemon 版本相同。')
      return
    }
    const { id, sha256, build, bridge, size } = info
    const version = `${build} · ${id.slice(0, 12)} (${Math.ceil(size / 1024)} KiB)`
    status.value = version
    confirm.value = {
      title: t('Use this daemon’s Web app?', '使用此 daemon 的 Web 版本？'),
      message: `${host.url}\n${version}\n\n` + t(
        'This code can access all saved pairings on this device. Continue only if you trust this daemon. Mogu will reload immediately.',
        '新代码可以访问本机保存的所有配对。请仅在信任此 daemon 时继续。下载后会立即重载。',
      ),
      confirm: t('Download and reload', '下载并重载'),
      async run() {
        if (!current() || busy.value || !androidUpdate.value) return
        busy.value = true
        status.value = t('Downloading…', '正在下载…')
        try {
          const bundle = await host.rpc(Methods.DaemonWebBundle, { sha256 }, { timeout: 60000 })
          if (!current()) return
          const data = bundle.data
          if (bundle.sha256 !== sha256 || bundle.id !== id || bundle.bridge !== bridge || bundle.build !== build ||
              bundle.size !== size || typeof data !== 'string' || data.length !== 4 * Math.ceil(size / 3)) throw new Error()
          status.value = t('Installing…', '正在安装…')
          await androidUpdate.value.plugin.install({ id, sha256, bridge, data })
        } catch {
          if (current()) status.value = t('Update failed. Check again.', '更新失败，请重新检查。')
        } finally {
          busy.value = false
        }
      },
    }
  } catch (e) {
    if (current()) status.value = isMoguError(e) && (e.code === Codes.UnknownMethod || e.code === Codes.NotFound)
      ? t('This daemon does not provide Web updates.', '此 daemon 不提供 Web 更新。')
      : t('Could not check for updates.', '无法检查更新。')
  } finally {
    busy.value = false
  }
}

function restore() {
  confirm.value = {
    title: t('Restore the built-in Web app?', '恢复 APK 内置 Web？'),
    message: t('Mogu will reload without removing saved pairings.', '应用会立即重载，保留已保存的配对。'),
    confirm: t('Restore and reload', '恢复并重载'),
    async run() {
      if (!androidUpdate.value?.updated || busy.value) return
      busy.value = true
      try {
        await androidUpdate.value.plugin.restore()
      } catch {
        status.value = t('Could not restore the built-in Web app.', '无法恢复内置 Web。')
      } finally {
        busy.value = false
      }
    },
  }
}
</script>

<template>
  <div v-if="androidUpdate && (!restoreOnly || androidUpdate.updated)" class="space-y-2">
    <div class="flex flex-wrap gap-2">
      <Button v-if="!restoreOnly" :disabled="busy || !source" data-testid="web-check" @click="check">
        {{ t('Check for Web updates', '检查 Web 更新') }}
      </Button>
      <Button v-if="androidUpdate.updated" :disabled="busy" data-testid="web-restore" @click="restore">
        {{ t('Restore built-in Web', '恢复内置 Web') }}
      </Button>
    </div>
    <p v-if="status" role="status" class="text-xs text-muted [overflow-wrap:anywhere]">{{ status }}</p>
    <ConfirmDialog v-if="confirm" v-bind="confirm" @close="confirm = undefined" />
  </div>
</template>
