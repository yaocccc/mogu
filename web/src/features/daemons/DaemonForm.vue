<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { normalizeURL } from '@/stores/connection'
import { isPaired, profileById, profileByURL, profileLabel, updateProfile } from '@/stores/daemons'
import { t } from '@/lib/i18n'
import { Button, Icon } from '@/ui'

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
const failure = ref('')
const duplicate = ref('')
const first = ref<HTMLInputElement | null>(null)

onMounted(async () => {
  await nextTick()
  first.value?.focus()
})

const moves = computed(() => {
  try {
    return !!profile.value && normalizeURL(url.value) !== profile.value.url && isPaired(props.id)
  } catch {
    return false
  }
})

function submit() {
  failure.value = ''
  duplicate.value = ''
  let u: string
  try {
    u = normalizeURL(url.value)
  } catch {
    failure.value = t('Enter a ws:// or wss:// address, or host:port.', '请输入 ws:// 或 wss:// 地址，或 host:port。')
    return
  }
  const other = profileByURL(u)
  if (other && other.id !== props.id) {
    duplicate.value = other.id
    failure.value = t('This address is already saved as ', '此地址已保存为 ') + profileLabel(other) + '.'
    return
  }
  updateProfile(props.id, { url: u, name: name.value })
  emit('done')
}

function onEsc(e: KeyboardEvent) {
  e.preventDefault()
  e.stopPropagation()
  emit('cancel')
}
</script>

<template>
  <form class="space-y-3" data-testid="daemon-form" data-mode="edit" @submit.prevent="submit" @keydown.esc="onEsc">
    <div class="flex items-center gap-2">
      <button
        type="button"
        class="-ml-1 flex h-7 w-7 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg"
        :aria-label="t('Back', '返回')"
        data-testid="daemon-form-back"
        @click="emit('cancel')"
      >
        <Icon name="back" :size="14" />
      </button>
      <h3 class="min-w-0 truncate text-sm font-semibold">{{ t('Edit ', '编辑 ') + (profile ? profileLabel(profile) : '') }}</h3>
    </div>
    <label class="block">
      <span class="mb-1 block text-xs font-medium text-muted">{{ t('Address', '地址') }}</span>
      <input
        ref="first"
        v-model="url"
        name="url"
        data-testid="connect-url"
        autocomplete="url"
        spellcheck="false"
        class="h-9 w-full rounded-lg border border-line bg-bg px-3 font-mono text-[13px] outline-none focus:border-accent"
      />
    </label>
    <p v-if="moves" class="text-xs text-warning" data-testid="edit-repair-note">{{ t('A new address must be paired again.', '更换地址后需要重新配对。') }}</p>
    <label class="block">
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
