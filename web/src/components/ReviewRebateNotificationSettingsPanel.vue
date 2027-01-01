<template>
  <ConsolePanel
    v-if="canManage"
    title="待人工通知"
    description="使用工单管理配置的企业微信通道。这里只控制评价返现的待人工通知，默认关闭。"
    data-notify-settings
  >
    <a-button v-if="!expanded" :disabled="loading" data-notify-expand @click="expand">配置企业微信通知</a-button>

    <template v-else>
      <a-form layout="vertical">
        <a-form-item label="启用待人工通知">
          <a-switch :checked="category" :disabled="switchDisabled" data-notify-enabled @update:checked="setCategory" />
          <div class="hint">关闭时提交照常进入人工队列，只是不推送；自动批准的提交不会推送。</div>
          <p v-if="loading" class="hint" role="status">正在读取工单通知配置…</p>
          <p v-else-if="loaded" class="hint" role="status" data-notify-status>{{ statusText }}</p>
        </a-form-item>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
        <a-space wrap>
          <a-button type="primary" :disabled="saveDisabled" :loading="saving" data-notify-save @click="save">保存通知配置</a-button>
          <a-button v-if="!loaded && error" :disabled="loading || saving" data-notify-retry @click="reload">重新读取</a-button>
          <a-button :disabled="loading || saving" data-notify-close @click="close">收起</a-button>
        </a-space>
      </a-form>
    </template>
  </ConsolePanel>
</template>

<script>
import { computed, inject, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { routeLocationKey } from 'vue-router'
import ConsolePanel from '@/components/ConsolePanel.vue'
import { getTicketNotificationConfig, saveTicketNotificationConfig } from '@/api/TicketApi'
import { getCurrentUserLogoutEpoch, isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser'
import { currentUserIdentity } from '@/utils/currentUserScope'

export default {
  name: 'ReviewRebateNotificationSettingsPanel',
  components: { ConsolePanel },
  emits: ['saved'],
  setup(props, { emit }) {
    const route = inject(routeLocationKey, null)
    const { currentUser } = useCurrentUserDisplay()
    const expanded = ref(false)
    const loaded = ref(false)
    const loading = ref(false)
    const saving = ref(false)
    const error = ref('')
    const settings = reactive({ enabled: false, configured: false, reviewRebateEnabled: false })
    const category = ref(false)
    let alive = true
    let requestVersion = 0

    const canManage = computed(() => {
      const user = currentUser.value
      const status = String(user?.status ?? 'enabled').trim().toLowerCase()
      return alive && Boolean(currentUserIdentity(user)) && isAdminUser(user) && !['banned', 'disabled', '0'].includes(status)
    })
    const owns = version => alive && version === requestVersion && canManage.value

    const channelAvailable = computed(() => settings.enabled && settings.configured)
    const busy = computed(() => !canManage.value || !expanded.value || !loaded.value || loading.value || saving.value)
    const switchDisabled = computed(() => busy.value || (!channelAvailable.value && !category.value))
    const saveDisabled = computed(() => busy.value ||
      category.value === settings.reviewRebateEnabled || (category.value && !channelAvailable.value))
    const statusText = computed(() => {
      if (!settings.configured) return '工单通道尚未配置，请在工单管理中配置。'
      if (!settings.enabled) return '工单通道已配置，但全局关闭；评价待人工通知未生效。'
      return settings.reviewRebateEnabled ? '评价待人工通知已生效。' : '工单通道可用，本类别未开启。'
    })

    function resetState() {
      requestVersion += 1
      expanded.value = false
      loaded.value = false
      loading.value = false
      saving.value = false
      error.value = ''
      category.value = false
      settings.enabled = false
      settings.configured = false
      settings.reviewRebateEnabled = false
    }

    function apply(response, expectedCategory) {
      const data = response?.data?.data ?? response?.data
      if (response?.status !== 200 || typeof data?.enabled !== 'boolean' ||
          typeof data?.configured !== 'boolean' || typeof data?.reviewRebateEnabled !== 'boolean' ||
          (expectedCategory !== undefined && data.reviewRebateEnabled !== expectedCategory)) {
        throw new Error('invalid ticket notification configuration')
      }
      settings.enabled = data.enabled
      settings.configured = data.configured
      settings.reviewRebateEnabled = data.reviewRebateEnabled
      category.value = data.reviewRebateEnabled
      loaded.value = true
    }

    async function load() {
      if (!canManage.value || loading.value || saving.value) return
      const version = ++requestVersion
      loaded.value = false
      category.value = false
      loading.value = true
      error.value = ''
      try {
        const response = await getTicketNotificationConfig()
        if (!owns(version)) return
        apply(response)
      } catch {
        if (owns(version)) error.value = '读取通知配置失败，请重试。'
      } finally {
        if (owns(version)) loading.value = false
      }
    }

    function expand() {
      if (!canManage.value || loading.value || saving.value) return
      expanded.value = true
      void load()
    }

    function reload() {
      if (!expanded.value) return
      void load()
    }

    function close() {
      if (loading.value || saving.value) return
      requestVersion += 1
      expanded.value = false
      error.value = ''
    }

    function setCategory(value) {
      if (switchDisabled.value || (value === true && !channelAvailable.value)) return
      category.value = value === true
      error.value = ''
    }

    async function save() {
      if (saveDisabled.value) return
      const version = ++requestVersion
      const requested = category.value
      saving.value = true
      error.value = ''
      try {
        const response = await saveTicketNotificationConfig({ reviewRebateEnabled: requested })
        if (!owns(version)) return
        apply(response, requested)
        emit('saved')
      } catch (err) {
        if (!owns(version)) return
        const detail = String(err?.response?.data?.message || err?.data?.message || err?.message || '').trim()
        error.value = detail && detail !== 'invalid ticket notification configuration' && detail !== '工单请求失败'
          ? `保存通知配置失败：${detail}`
          : '保存通知配置失败，请重试。'
      } finally {
        if (owns(version)) saving.value = false
      }
    }

    watch(
      () => [
        currentUserIdentity(currentUser.value),
        currentUser.value?.role,
        currentUser.value?.status,
        getCurrentUserLogoutEpoch(),
        route?.path,
      ],
      resetState,
      { flush: 'sync' },
    )
    onBeforeUnmount(() => {
      alive = false
      requestVersion += 1
    })

    return { canManage, expanded, loaded, loading, saving, error, category, statusText, switchDisabled, saveDisabled, expand, reload, close, setCategory, save }
  },
}
</script>
