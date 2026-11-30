<template>
  <ConsolePanel
    title="待人工通知"
    description="转入人工复核时推送到独立的企业微信群机器人；与工单、风控通知互不影响，默认关闭。"
    data-notify-settings
  >
    <a-button v-if="!expanded" :disabled="loading" data-notify-expand @click="expand">配置企业微信通知</a-button>

    <template v-else>
      <a-form layout="vertical" :disabled="saving">
        <a-form-item label="启用待人工通知">
          <a-switch :checked="form.enabled" data-notify-enabled @update:checked="value => (form.enabled = value === true)" />
          <div class="hint">关闭时提交照常进入人工队列，只是不推送；自动批准的提交不会推送。</div>
        </a-form-item>
        <a-form-item label="Webhook 地址">
          <a-input
            :value="form.webhookUrl"
            data-notify-webhook
            placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..."
            @update:value="value => (form.webhookUrl = value)"
          />
          <div v-if="settings.configured" class="hint">当前已配置：{{ settings.preview }}</div>
          <div class="hint">地址只保存在服务端，读回时只显示掩码。</div>
        </a-form-item>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
        <a-space>
          <a-button type="primary" :loading="saving" data-notify-save @click="save">保存通知配置</a-button>
          <a-button :disabled="saving" @click="close">收起</a-button>
        </a-space>
      </a-form>
    </template>
  </ConsolePanel>
</template>

<script>
import { reactive, ref } from 'vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import { getReviewRebateNotifySettings, updateReviewRebateNotifySettings } from '@/api/ReviewRebateApi'

// 评价返现「待人工通知」配置卡片（TODO.md §16.5）。
//
// 为什么默认收起、展开时才读：这份配置含「有没有配 webhook、掩码是多少」，
// 与提交列表无关；页面一进来就多打一个请求既浪费，也会让其它用例被迫为它准备夹具。
export default {
  name: 'ReviewRebateNotificationSettingsPanel',
  components: { ConsolePanel },
  emits: ['saved'],
  setup(props, { emit }) {
    const expanded = ref(false)
    const loading = ref(false)
    const saving = ref(false)
    const error = ref('')
    const settings = reactive({ enabled: false, configured: false, preview: '' })
    const form = reactive({ enabled: false, webhookUrl: '' })

    function apply(payload) {
      settings.enabled = payload?.enabled === true
      settings.configured = payload?.configured === true
      settings.preview = String(payload?.preview || '')
      form.enabled = settings.enabled
      // 读回的 webhookUrl 恒为空：留空表示「不改动」，由服务端保留原值。
      form.webhookUrl = ''
    }

    async function expand() {
      expanded.value = true
      if (loading.value) return
      loading.value = true
      error.value = ''
      try {
        const res = await getReviewRebateNotifySettings()
        if (res?.status === 200) apply(res.data)
        else error.value = String(res?.data?.message || '读取通知配置失败')
      } catch {
        error.value = '读取通知配置失败'
      } finally {
        loading.value = false
      }
    }

    function close() {
      expanded.value = false
      error.value = ''
    }

    async function save() {
      if (saving.value) return
      const webhook = String(form.webhookUrl || '').trim()
      if (form.enabled && !webhook && !settings.configured) {
        error.value = '启用通知前必须先填写企业微信 Webhook 地址'
        return
      }
      saving.value = true
      error.value = ''
      try {
        const res = await updateReviewRebateNotifySettings({ enabled: form.enabled === true, webhookUrl: webhook })
        if (res?.status === 200) {
          apply(res.data)
          emit('saved')
        } else {
          error.value = String(res?.data?.message || '保存通知配置失败')
        }
      } catch {
        error.value = '保存通知配置失败'
      } finally {
        saving.value = false
      }
    }

    return { expanded, loading, saving, error, settings, form, expand, close, save }
  },
}
</script>
