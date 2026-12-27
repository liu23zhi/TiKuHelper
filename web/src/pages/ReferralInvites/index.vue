<template>
 <div class="console-page">
  <ConsolePageHeading title="邀请码管理" description="查看全站账户的邀请码与邀请人数。邀请码公开可分享，不能作为登录或接口凭据。" />
  <ConsolePanel title="邀请码列表">
   <a-input-search v-model:value="keyword" placeholder="邀请码 / 用户名 / 昵称 / 手机号" @search="search" style="max-width:400px;margin-bottom:16px" />
   <a-alert v-if="error" :message="error" type="error" show-icon />
   <ConsoleTableShell label="邀请码列表">
    <a-table :columns="columns" :data-source="rows" :loading="loading" row-key="userId" :pagination="pagination" @change="changePage" table-layout="fixed" :scroll="{x:tableScrollX}">
     <template #bodyCell="{column,record}">
      <span v-if="column.key === 'userId'">{{ record.userId || '—' }}</span>
      <span v-else-if="column.key === 'username'">{{ record.username?.trim() || '—' }}</span>
      <span v-else-if="column.key === 'createdAt'">{{ record.createdAt ? new Date(record.createdAt).toLocaleString() : '—' }}</span>
     </template>
    </a-table>
   </ConsoleTableShell>
  </ConsolePanel>
 </div>
</template>
<script setup>
defineOptions({ name: 'ReferralInvitesPage' })
import {computed,onMounted,onBeforeUnmount,ref,watch} from 'vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import ConsoleTableShell from '@/components/ConsoleTableShell.vue'
import request from '@/utils/request'
import {useCurrentUserDisplay,isAdminUser,getCurrentUserLogoutEpoch} from '@/utils/currentUser'
import {currentUserIdentity} from '@/utils/currentUserScope'
import {sumTableColumnWidths} from '@/utils/tableLayout.mjs'
const {currentUser}=useCurrentUserDisplay(),keyword=ref(''),applied=ref(''),rows=ref([]),page=ref(1),total=ref(0),loading=ref(false),error=ref('')
let alive=true,revision=0
const columns = [
  { title: '用户 ID', key: 'userId', dataIndex: 'userId', width: 116 },
  { title: '用户名', key: 'username', dataIndex: 'username', width: 144 },
  { title: '昵称', dataIndex: 'nickname', width: 154 },
  { title: '邀请码', dataIndex: 'code', width: 138 },
  { title: '邀请人数', dataIndex: 'invitedCount', width: 110 },
  { title: '生成时间', key: 'createdAt', width: 206 },
]
const tableScrollX = sumTableColumnWidths(columns)
const pagination=computed(()=>({current:page.value,pageSize:20,total:total.value}))
async function load(){if(!alive||!isAdminUser(currentUser.value))return;const key=++revision,identity=currentUserIdentity(currentUser.value),logout=getCurrentUserLogoutEpoch();const owns=()=>alive&&key===revision&&isAdminUser(currentUser.value)&&identity===currentUserIdentity(currentUser.value)&&logout===getCurrentUserLogoutEpoch();loading.value=true;error.value='';try{const res=await request({url:'/api/admin/referral-invites',method:'get',params:{keyword:applied.value,page:page.value,pageSize:20},errorFeedback:'local'});if(!owns())return;if(res.status!==200)throw res;rows.value=res.data.data||[];total.value=res.data.total||0}catch{if(owns())error.value='邀请码读取失败，请重新查询'}finally{if(owns())loading.value=false}}
function search(){applied.value=keyword.value.trim();page.value=1;void load()}
function changePage(value){page.value=value.current;void load()}
watch(()=>[currentUserIdentity(currentUser.value),currentUser.value?.role,getCurrentUserLogoutEpoch()],()=>{revision++;rows.value=[];total.value=0;loading.value=false;error.value='';if(isAdminUser(currentUser.value))void load()},{flush:'sync'})
onMounted(load);onBeforeUnmount(()=>{alive=false;revision++;rows.value=[]})
</script>
