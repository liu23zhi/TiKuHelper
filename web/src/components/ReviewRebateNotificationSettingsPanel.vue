<template>
  <ConsolePanel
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
        <a-space>
          <a-button type="primary" :disabled="saveDisabled" :loading="saving" data-notify-save @click="save">保存通知配置</a-button>
          <a-button :disabled="loading || saving" data-notify-close @click="close">收起</a-button>
        </a-space>
      </a-form>
    </template>
  </ConsolePanel>
</template>

<script>
import { computed, reactive, ref } from 'vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import { getTicketNotificationConfig, saveTicketNotificationConfig } from '@/api/TicketApi'

export default {
  name: 'ReviewRebateNotificationSettingsPanel',
  components: { ConsolePanel },
  emits: ['saved'],
  setup(props, { emit }) {
    const expanded = ref(false)
    const loaded = ref(false)
    const loading = ref(false)
    const saving = ref(false)
    const error = ref('')
    const settings = reactive({ enabled: false, configured: false, reviewRebateEnabled: false })
    const category = ref(false)
    const channelAvailable = computed(() => settings.enabled && settings.configured)
    const busy = computed(() => !expanded.value || !loaded.value || loading.value || saving.value)
    const switchDisabled = computed(() => busy.value || (!channelAvailable.value && !category.value))
    const saveDisabled = computed(() => busy.value ||
      category.value === settings.reviewRebateEnabled || (category.value && !channelAvailable.value))
    const statusText = computed(() => {
      if (!settings.configured) return '工单通道尚未配置，请在工单管理中配置。'
      if (!settings.enabled) return '工单通道已配置，但全局关闭；评价待人工通知未生效。'
      return settings.reviewRebateEnabled ? '评价待人工通知已生效。' : '工单通道可用，本类别未开启。'
    })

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

    async function expand() {
      if (loading.value || saving.value) return
      expanded.value = true
      loaded.value = false
      category.value = false
      loading.value = true
      error.value = ''
      try {
        apply(await getTicketNotificationConfig())
      } catch {
        error.value = '读取通知配置失败，请收起后重试。'
      } finally {
        loading.value = false
      }
    }

    function close() {
      if (loading.value || saving.value) return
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
      const requested = category.value
      saving.value = true
      error.value = ''
      try {
        apply(await saveTicketNotificationConfig({ reviewRebateEnabled: requested }), requested)
        emit('saved')
      } catch {
        error.value = '保存通知配置失败，请重试。'
      } finally {
        saving.value = false
      }
    }

    return { expanded, loaded, loading, saving, error, category, statusText, switchDisabled, saveDisabled, expand, close, setCategory, save }
  },
}
</script>
