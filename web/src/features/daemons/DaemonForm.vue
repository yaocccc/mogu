<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { tryNormalizeURL } from '@/stores/connection'
import { canFollowAtStartup, isPaired, profileById, profileByURL, profileLabel, updateProfile } from '@/stores/daemons'
import { t } from '@/lib/i18n'
import { Button, Icon } from '@/ui'
import DaemonField from './DaemonField.vue'
import FormHeading from './FormHeading.vue'

/**
 * Rename a saved daemon or change its address. A new address drops the
 * device credential (it belongs to the daemon at the old one), so the daemon
 * must be paired again. Adding a daemon is pairing (DaemonPair.vue).
 */
const props = defineProps<{ id: string }>()
const emit = defineEmits<{ cancel: []; done: []; show: [id: string] }>()

const profile = computed(() => profileById(props.id))
const url = ref(profile.value?.url ?? '')
const name = ref(profile.value?.name ?? '')
const eligible = computed(() => !!profile.value && canFollowAtStartup(profile.value))
const follow = ref(!!profile.value?.followAtStartup)
const failure = ref('')
const duplicate = ref('')
const first = ref<InstanceType<typeof DaemonField>>()

onMounted(async () => {
  await nextTick()
  first.value?.focus()
})

const normalized = computed(() => tryNormalizeURL(url.value))
const moves = computed(() => !!profile.value && !!normalized.value && normalized.value !== profile.value.url && isPaired(props.id))

function submit() {
  failure.value = ''
  duplicate.value = ''
  const u = normalized.value
  if (!u) {
    failure.value = t('Enter a ws:// or wss:// address, or host:port.', '请输入 ws:// 或 wss:// 地址，或 host:port。')
    return
  }
  const other = profileByURL(u)
  if (other && other.id !== props.id) {
    duplicate.value = other.id
    failure.value = t('This address is already saved as ', '此地址已保存为 ') + profileLabel(other) + '.'
    return
  }
  updateProfile(props.id, { url: u, name: name.value, followAtStartup: follow.value })
  emit('done')
}

</script>

<template>
  <form class="space-y-3" data-testid="daemon-form" data-mode="edit" @submit.prevent="submit" @keydown.esc.stop.prevent="emit('cancel')">
    <FormHeading back :title="t('Edit ', '编辑 ') + (profile ? profileLabel(profile) : '')" @cancel="emit('cancel')" />
    <DaemonField ref="first" v-model="url" mono name="url" data-testid="connect-url" autocomplete="url" :label="t('Address', '地址')" />
    <p v-if="moves" class="text-xs text-warning" data-testid="edit-repair-note">{{ t('A new address must be paired again.', '更换地址后需要重新配对。') }}</p>
    <DaemonField v-model="name" name="daemon-name" data-testid="connect-name" maxlength="64" :label="t('Name (optional)', '名称（可选）')"
      :placeholder="t('localhost, or the daemon\'s host name', 'localhost 或 daemon 的主机名')" />
    <label v-if="profile && !moves" class="flex min-h-11 items-start gap-2 text-ui" :class="eligible ? 'cursor-pointer' : 'text-dim'">
      <input v-model="follow" type="checkbox" class="mt-0.5 size-4 shrink-0 accent-[var(--mg-accent)]"
        data-testid="daemon-follow" :disabled="!eligible" />
      <span>
        {{ t('Follow active sessions on startup', '启动时关注活跃会话') }}
        <span class="block text-caption text-dim">{{ eligible
          ? t('Next time you open Mogu Web, connect in the background after your workspace connects.', '下次打开 Mogu Web 时，工作区连接成功后将在后台连接此机器。')
          : t('Requires a saved pairing. Allow browser storage and pair again.', '需要已保存的配对。请允许浏览器存储后重新配对。') }}</span>
      </span>
    </label>
    <div v-if="failure" class="flex gap-2 rounded-lg bg-danger-soft px-3 py-2 text-[13px] text-danger" role="alert" data-testid="connect-error">
      <Icon name="alert" class="mt-0.5 shrink-0" />
      <span class="min-w-0">
        {{ failure }}
        <button v-if="duplicate" type="button" class="ml-1 underline" data-testid="connect-show-duplicate" @click="emit('show', duplicate)">{{ t('Show it', '查看') }}</button>
      </span>
    </div>
    <div class="flex justify-end">
      <Button type="submit" variant="primary" size="sm" data-testid="connect-submit">{{ t('Save', '保存') }}</Button>
    </div>
  </form>
</template>
