<template>
 <div class="console-page" :class="{ 'referral-invites--embedded': embedded }">
  <ConsolePageHeading v-if="!embedded" title="邀请码管理" description="查看全站账户的邀请码与邀请人数。邀请码公开可分享，不能作为登录或接口凭据。" />
  <ConsolePanel title="邀请码列表">
   <a-input-search v-model:value="keyword" placeholder="邀请码 / 用户名 / 昵称 / 手机号" @search="search" style="max-width:400px;margin-bottom:16px" />
   <a-alert v-if="error" :message="error" type="error" show-icon style="margin-bottom:16px">
    <template #action>
     <a-button size="small" :loading="loading" @click="load">重试</a-button>
    </template>
   </a-alert>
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
defineProps({ embedded: { type: Boolean, default: false } })
import {computed,onMounted,onBeforeUnmount,ref,watch} from 'vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import ConsoleTableShell from '@/components/ConsoleTableShell.vue'
import request from '@/utils/request'
import {useCurrentUserDisplay,isAdminUser,getCurrentUserLogoutEpoch} from '@/utils/currentUser'
import {buildTablePreferenceScope,useTablePaginationPreferences} from '@/composables/useTablePreferences.mjs'
import {currentUserIdentity} from '@/utils/currentUserScope'
import {sumTableColumnWidths} from '@/utils/tableLayout.mjs'
const {currentUser}=useCurrentUserDisplay(),keyword=ref(''),applied=ref(''),rows=ref([]),page=ref(1),pageSize=ref(20),total=ref(0),loading=ref(false),error=ref('')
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
const pagePref = useTablePaginationPreferences({ pageKey: 'ReferralInvites', scope: () => buildTablePreferenceScope(currentUser.value), defaultPageSize: 20 })
pageSize.value = pagePref.pageSize.value
watch(() => pagePref.pageSize.value, size => { pageSize.value = size }, { flush: 'sync' })
const pagination=computed(()=>({current:page.value,pageSize:pageSize.value,total:total.value,showSizeChanger:true,pageSizeOptions:['10','20','50','100'],showTotal:v=>`共 ${v} 条`}))
async function load(){if(!alive||!isAdminUser(currentUser.value))return;const key=++revision,identity=currentUserIdentity(currentUser.value),logout=getCurrentUserLogoutEpoch();const owns=()=>alive&&key===revision&&isAdminUser(currentUser.value)&&identity===currentUserIdentity(currentUser.value)&&logout===getCurrentUserLogoutEpoch();loading.value=true;error.value='';try{const res=await request({url:'/api/admin/referral-invites',method:'get',params:{keyword:applied.value,page:page.value,pageSize:pageSize.value},errorFeedback:'local'});if(!owns())return;if(res.status!==200)throw res;rows.value=res.data.data||[];total.value=res.data.total||0}catch{if(owns()){rows.value=[];total.value=0;error.value='邀请码读取失败，请重试'}}finally{if(owns())loading.value=false}}
function search(){applied.value=keyword.value.trim();page.value=1;void load()}
function changePage(value){const nextSize=Number(value?.pageSize)||pageSize.value;page.value=nextSize!==pageSize.value?1:(Number(value?.current)||1);pageSize.value=pagePref.setPageSize(nextSize);void load()}
watch(()=>[currentUserIdentity(currentUser.value),currentUser.value?.role,getCurrentUserLogoutEpoch()],()=>{revision++;rows.value=[];total.value=0;loading.value=false;error.value='';if(isAdminUser(currentUser.value))void load()},{flush:'sync'})
onMounted(load);onBeforeUnmount(()=>{alive=false;revision++;rows.value=[]})
</script>
