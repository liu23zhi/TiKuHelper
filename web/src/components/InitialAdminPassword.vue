<template>
  <a-modal :open="visible" title="建议修改管理员初始密码" :footer="null" :closable="!busy"
           :mask-closable="false" :keyboard="!busy" @cancel="save(true)" destroy-on-close>
    <a-alert type="warning" show-icon message="当前仍在使用公开的初始密码。请在对外开放服务前修改，避免他人登录管理台。" />
    <a-form layout="vertical" @finish="save(false)">
      <a-form-item label="新密码" style="margin-top: 16px">
        <a-input-password v-model:value="password" :disabled="busy" autocomplete="new-password" placeholder="建议组合大小写字母、数字和符号" />
      </a-form-item>
      <a-form-item label="确认新密码" :help="error" :validate-status="error ? 'error' : ''">
        <a-input-password v-model:value="confirm" :disabled="busy" autocomplete="new-password" placeholder="再次输入新密码" />
      </a-form-item>
      <a-space>
        <a-button :disabled="busy" @click="save(true)">暂时跳过</a-button>
        <a-button html-type="submit" type="primary" :loading="busy">修改并重新登录</a-button>
      </a-space>
    </a-form>
  </a-modal>
</template>

<script setup>
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { message } from 'ant-design-vue'
import { getInitialPasswordPrompt, answerInitialPasswordPrompt } from '@/api/TikuComponentApi'
import { clearStoredCurrentUser, getCurrentSessionRevision, getStoredCurrentUser } from '@/utils/currentUser'

const visible = ref(false)
const password = ref('')
const confirm = ref('')
const error = ref('')
const busy = ref(false)
const revision = getCurrentSessionRevision()
let active = true
const current = () => active && revision === getCurrentSessionRevision()
onBeforeUnmount(() => { active = false; password.value = ''; confirm.value = '' })
onMounted(async () => {
  try {
    const res = await getInitialPasswordPrompt()
    if (current() && res?.status === 200) visible.value = res.data?.defaultAdminCredential === true
  } catch { /* A failed reminder must never block the console. */ }
})
async function save(skip) {
  if (!visible.value || !current() || busy.value) return
  if (!skip && (!password.value.trim() || password.value !== confirm.value)) {
    error.value = password.value.trim() ? '两次输入的密码不一致' : '请输入新密码'
    return
  }
  busy.value = true
  error.value = ''
  try {
    const res = await answerInitialPasswordPrompt(skip ? { skip } : { password: password.value })
    if (!current()) return
    if (res?.status !== 200) {
      if (!skip) { error.value = res?.message || '保存失败，请重试'; return }
      message.warning('本次已跳过，下次登录可能再次提示')
    }
    visible.value = false
    password.value = ''; confirm.value = ''
    if (!skip && res?.data?.changed) {
      const adminEntry = getStoredCurrentUser()?.adminEntry === true
      clearStoredCurrentUser()
      window.location.replace(adminEntry ? '/admin-login' : '/login')
    }
  } catch {
    if (skip) visible.value = false
    else error.value = '未能确认密码是否已更新，请重新登录核对'
  } finally { busy.value = false }
}
</script>
