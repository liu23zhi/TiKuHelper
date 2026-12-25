<template>
 <section v-if="eligible" class="ticket-account-actions">
  <h3>账号处理</h3>
  <p>处理账号 {{ accountLabel }}</p>
  <a-alert v-if="error" type="error" :message="error" show-icon />
  <a-form :model="form" layout="vertical" :disabled="busy" @finish="submit">
   <a-form-item label="处理动作"><a-select v-model:value="form.action" :options="options" /></a-form-item>
   <p v-if="form.action === resolveAppealAction">请先核对申诉及处理账号。此操作只解除账号封禁，不改变停用、注销或设备限制。</p>
   <a-form-item v-if="form.action==='phone'||form.action==='wechat'" :label="form.action==='phone'?'新的手机号（留空解绑）':'新的微信 ID（留空解绑）'"><a-input v-model:value="form.value" autocomplete="off" /><small>已被其他账号占用的绑定不会被强制抢占。</small></a-form-item>
   <a-form-item v-if="form.action==='ban'" label="封禁时长（小时，0 为永久）"><a-input-number v-model:value="form.durationAmount" :min="0" :precision="0" /></a-form-item>
   <a-form-item label="处理原因"><a-textarea v-model:value="form.reason" :rows="2" /></a-form-item>
   <a-button type="primary" html-type="submit" :loading="busy" :disabled="!form.reason.trim()">确认处理</a-button>
  </a-form>
 </section>
</template>
<script setup>
import {computed,reactive,ref,watch,onBeforeUnmount} from 'vue'
import {Modal,message} from 'ant-design-vue'
import {submitTicketAccountAction} from '@/api/TicketApi'
import {useCurrentUserDisplay,isAdminUser,getCurrentUserLogoutEpoch} from '@/utils/currentUser'
import {currentUserIdentity} from '@/utils/currentUserScope'
import {formatAdminUserIdentity} from '@/utils/adminUserIdentity.mjs'
const props=defineProps({ticket:{type:Object,default:null},appealTarget:{type:Object,default:null},active:{type:Boolean,default:true}}),emit=defineEmits(['updated'])
const {currentUser}=useCurrentUserDisplay(),busy=ref(false),error=ref(''),form=reactive({action:'unban',value:'',reason:'',durationAmount:24})
const resolveAppealAction = 'resolve_appeal'
const canResolveAppeal = computed(() =>
  ['account', 'blacklist_appeal'].includes(props.ticket?.category) &&
  ['open', 'pending'].includes(props.ticket?.status))
const options = computed(() => [
  ...(canResolveAppeal.value ? [{ value: resolveAppealAction, label: '通过申诉并解封' }] : []),
  { value: 'unban', label: '仅解除账号封禁（不更新工单）' },
  { value: 'ban', label: '封禁账号' },
  { value: 'phone', label: '绑定 / 解绑手机号' },
  { value: 'wechat', label: '绑定 / 解绑微信' },
])
let alive=true,version=0,confirmation=null
const targetId = computed(() => props.appealTarget?.id ?? props.ticket?.userId)
const accountLabel = computed(() => formatAdminUserIdentity(props.appealTarget?.username || props.ticket?.userName, targetId.value))
const eligible = computed(() => alive && props.active && isAdminUser(currentUser.value) &&
  !['banned', 'disabled'].includes(String(currentUser.value?.status || '')) &&
  !['archived', 'missing'].includes(props.appealTarget?.status) && targetId.value &&
  ['account', 'account_rebind', 'blacklist_appeal'].includes(props.ticket?.category))

async function submit() {
  if (!eligible.value || busy.value || confirmation || !form.reason.trim()) return
  const key = version
  const ticketId = props.ticket.id
  const userId = targetId.value
  const logout = getCurrentUserLogoutEpoch()
  const payload = { ...form, reason: form.reason.trim(), durationUnit: 'hour' }
  const resolving = payload.action === resolveAppealAction
  if (resolving && !canResolveAppeal.value) return
  const owns = () => eligible.value && key === version && ticketId === props.ticket?.id &&
    userId === targetId.value && logout === getCurrentUserLogoutEpoch()
  confirmation = Modal.confirm({
    title: resolving ? '确认通过申诉并解封？' : `确认处理账号 ${accountLabel.value}？`,
    content: resolving
      ? `解除 ${accountLabel.value} 的封禁，并将本工单标为已解决。`
      : accountLabel.value,
    onCancel: () => { confirmation = null },
    onOk: async () => {
      confirmation = null
      if (!owns()) return
      busy.value = true
      error.value = ''
      try {
        const response = await submitTicketAccountAction(ticketId, payload)
        if (!owns()) return
        if (resolving) {
          const receipt = response?.data
          if (response?.status !== 200 || receipt?.ticketId !== Number(ticketId) ||
              receipt?.targetUserId !== Number(userId) || receipt?.status !== 'resolved' || receipt?.banned !== false) {
            error.value = '未收到有效的申诉处理回执，请刷新核对工单和账号状态，勿直接重复提交。'
            return
          }
          message.success('申诉已通过，账号封禁已解除，工单已解决')
          emit('updated', receipt)
        } else {
          message.success('账号处理完成')
          emit('updated')
        }
      } catch (failure) {
        if (owns()) error.value = failure?.data?.message || failure?.message || '账号处理失败，请核对后重试'
      } finally {
        if (owns()) busy.value = false
      }
    },
  })
}

watch(() => [props.active, props.ticket?.id, props.ticket?.status, targetId.value, props.appealTarget?.status,
  currentUserIdentity(currentUser.value), currentUser.value?.role, currentUser.value?.status, getCurrentUserLogoutEpoch()], () => {
  version++
  confirmation?.destroy()
  confirmation = null
  busy.value = false
  error.value = ''
  Object.assign(form, { action: 'unban', value: '', reason: '', durationAmount: 24 })
}, { flush: 'sync' })
onBeforeUnmount(()=>{alive=false;version++;confirmation?.destroy()})
</script>
<style scoped>.ticket-account-actions{margin:20px 0;padding:20px;border:1px solid var(--console-border);border-radius:12px}.ticket-account-actions h3{margin-top:0}.ticket-account-actions .ant-select{width:100%}</style>
