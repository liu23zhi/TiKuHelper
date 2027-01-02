<template>
  <div class="aux-device-panel" data-aux-device-panel>
    <!-- 1. 授权策略 -->
    <ConsolePanel
      title="辅助设备授权策略"
      description="按 CH552 芯片唯一标识（8 位十六进制 SN）控制哪些辅助设备允许在线烧录与更新固件。"
    >
      <a-alert v-if="policyError" type="error" show-icon :message="policyError" class="panel-alert" />
      <div class="policy-row">
        <a-radio-group
          :value="authMode"
          data-aux-policy-mode
          :disabled="policyLoading || policySaving"
          @update:value="val => { authMode = val }"
        >
          <a-radio value="blacklist_only">仅禁止黑名单设备（默认放行未拉黑设备）</a-radio>
          <a-radio value="whitelist_only">仅支持白名单设备（未入白名单一律拒绝）</a-radio>
        </a-radio-group>
        <a-button
          type="primary"
          data-aux-policy-save
          :loading="policySaving"
          :disabled="policyLoading || authMode === savedAuthMode"
          @click="savePolicy"
        >保存授权模式</a-button>
      </div>
      <a-alert
        v-if="authMode === 'whitelist_only'"
        type="warning"
        show-icon
        class="panel-alert"
        message="当前为白名单模式：仅状态为“白名单”的 CH552 芯片 SN 允许通过 WebHID 拉取固件与更新配置。"
      />
    </ConsolePanel>

    <!-- 2. 辅助设备清单（SN 管理） -->
    <ConsolePanel
      title="辅助设备管理（芯片唯一 SN）"
      description="使用 CH552 芯片唯一 ID 作为设备 SN。支持直接通过 WebHID 读取当前插入设备的 SN 并设置白名单/黑名单状态。"
    >
      <div class="toolbar">
        <a-input
          v-model:value="deviceFilter.keyword"
          placeholder="搜索 SN 或备注标签"
          style="width: 220px"
          allow-clear
          @pressEnter="loadDevices(1)"
        />
        <a-select
          v-model:value="deviceFilter.status"
          style="width: 150px"
          aria-label="按设备状态筛选"
          :options="deviceStatusFilterOptions"
          @change="loadDevices(1)"
        />
        <a-button :loading="devicesLoading" @click="loadDevices(1)">查询</a-button>
        <a-button data-aux-read-sn :loading="readingSn" @click="handleReadHardwareSn">
          读取当前 CH552 SN
        </a-button>
        <a-button type="primary" data-aux-add-device @click="openDeviceModal()">登记设备</a-button>
      </div>

      <a-alert v-if="devicesError" type="error" show-icon :message="devicesError" class="panel-alert" />

      <a-table
        bordered
        size="small"
        row-key="id"
        :columns="deviceColumns"
        :data-source="devices"
        :loading="devicesLoading"
        :pagination="devicePagination"
        :scroll="{ x: 980 }"
        :locale="{ emptyText: '暂无已登记的 CH552 辅助设备' }"
        @change="onDeviceTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'sn'">
            <code class="mono-sn">{{ record.sn }}</code>
          </template>
          <template v-else-if="column.key === 'status'">
            <a-tag :color="statusTagColor(record.status)">{{ statusLabel(record.status) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'versions'">
            <span>Boot0 v{{ record.lastBoot0Version || 0 }} (ABI {{ record.lastBoot0Abi || 0 }}) / OnlyA v{{ record.lastAppVersion || 0 }}</span>
          </template>
          <template v-else-if="column.key === 'lastFlashUser'">
            <UserEntityLink
              v-if="record.lastFlashUserId"
              :user-id="record.lastFlashUserId"
              :username="record.lastFlashUsername"
            />
            <span v-else>—</span>
          </template>
          <template v-else-if="column.key === 'lastSeenAt'">
            {{ formatDateTime(record.lastSeenAt) }}
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space size="small" wrap>
              <a-button
                v-if="record.status !== 'whitelist'"
                type="link"
                size="small"
                @click="quickChangeDeviceStatus(record, 'whitelist')"
              >设为白名单</a-button>
              <a-button
                v-if="record.status !== 'blacklist'"
                type="link"
                size="small"
                danger
                @click="quickChangeDeviceStatus(record, 'blacklist')"
              >拉黑</a-button>
              <a-button
                v-if="record.status !== 'normal'"
                type="link"
                size="small"
                @click="quickChangeDeviceStatus(record, 'normal')"
              >恢复普通</a-button>
              <a-button type="link" size="small" @click="openDeviceModal(record)">编辑</a-button>
              <a-popconfirm
                title="删除此辅助设备记录？"
                description="仅删除清单记录，不清空设备历史使用日志。"
                ok-text="删除"
                cancel-text="取消"
                @confirm="handleDeleteDevice(record)"
              >
                <a-button type="link" size="small" danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </ConsolePanel>

    <!-- 3. 辅助设备使用记录 -->
    <ConsolePanel
      title="辅助设备使用记录"
      description="记录脚本启动首步检测到的 CH552 芯片 SN，并与脚本运行会话、客户端诊断日志及用户账号自动关联。"
    >
      <div class="toolbar">
        <a-input
          v-model:value="usageFilter.sn"
          placeholder="芯片 SN（8 位十六进制）"
          style="width: 190px"
          maxlength="8"
          allow-clear
          data-aux-usage-sn-filter
          @pressEnter="loadUsageLogs(1)"
        />
        <a-input
          v-model:value="usageFilter.userId"
          placeholder="用户 ID"
          style="width: 120px"
          allow-clear
          @pressEnter="loadUsageLogs(1)"
        />
        <a-input
          v-model:value="usageFilter.scriptId"
          placeholder="脚本 ID"
          style="width: 120px"
          allow-clear
          @pressEnter="loadUsageLogs(1)"
        />
        <a-button :loading="usageLoading" @click="loadUsageLogs(1)">查询记录</a-button>
      </div>

      <a-alert v-if="usageError" type="error" show-icon :message="usageError" class="panel-alert" />

      <a-table
        bordered
        size="small"
        row-key="id"
        :columns="usageColumns"
        :data-source="usageLogs"
        :loading="usageLoading"
        :pagination="usagePagination"
        :scroll="{ x: 1020 }"
        :locale="{ emptyText: '暂无辅助设备使用记录' }"
        @change="onUsageTableChange"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'detectedAt'">
            {{ formatDateTime(record.detectedAt || record.createdAt) }}
          </template>
          <template v-else-if="column.key === 'sn'">
            <code class="mono-sn">{{ record.sn }}</code>
            <a-tag v-if="record.deviceStatus" :color="statusTagColor(record.deviceStatus)" style="margin-left: 6px">
              {{ statusLabel(record.deviceStatus) }}
            </a-tag>
            <div v-if="record.deviceLabel" class="sub-hint">{{ record.deviceLabel }}</div>
          </template>
          <template v-else-if="column.key === 'user'">
            <UserEntityLink v-if="record.userId" :user-id="record.userId" :username="record.username" />
            <span v-else>—</span>
          </template>
          <template v-else-if="column.key === 'script'">
            <span v-if="record.scriptName">{{ record.scriptName }}</span>
            <span v-else-if="record.scriptId">#{{ record.scriptId }}</span>
            <span v-else>—</span>
            <div v-if="record.shortCode" class="sub-hint"><code>{{ record.shortCode }}</code></div>
          </template>
          <template v-else-if="column.key === 'source'">
            <a-tag>{{ usageSourceLabel(record.source) }}</a-tag>
          </template>
          <template v-else-if="column.key === 'link'">
            <a-button type="link" size="small" @click="jumpToExtensionLogs(record.sn)">查看诊断日志</a-button>
          </template>
        </template>
      </a-table>
    </ConsolePanel>

    <!-- 4. CH552 固件版本管理 -->
    <ConsolePanel
      title="CH552 固件版本管理"
      description="上传 firmware/Ch552WebHid 编译产物（.zip 完整发布包，或 .bin / .hex / .json），服务端自动解析校验 Boot0、OnlyA、Boot0Copier 头部及 ABI 兼容性。"
    >
      <div v-if="currentFirmware" class="current-fw-banner" data-aux-current-firmware>
        <div>
          <strong>当前生效固件：</strong>
          <code>v{{ currentFirmware.version }}</code>
          <a-tag :color="currentFirmware.source === 'uploaded' ? 'blue' : 'green'" style="margin-left: 8px">
            {{ currentFirmware.source === 'uploaded' ? '管理员上传发布' : '镜像内置默认' }}
          </a-tag>
        </div>
        <div class="sub-hint">
          Boot0 v{{ currentFirmware.boot0Version }} (ABI v{{ currentFirmware.boot0Abi }}) ·
          OnlyA v{{ currentFirmware.appVersion }} ·
          Boot0Copier v{{ currentFirmware.copierVersion }}
          <template v-if="currentFirmware.fullSha256"> · SHA-256 <code>{{ currentFirmware.fullSha256.slice(0, 16) }}…</code></template>
        </div>
      </div>

      <div class="toolbar">
        <a-input
          v-model:value="fwUploadForm.version"
          placeholder="版本标签（可选，默认取清单）"
          style="width: 190px"
          :disabled="fwUploading"
        />
        <a-input
          v-model:value="fwUploadForm.remark"
          placeholder="更新说明（可选）"
          style="width: 220px"
          :disabled="fwUploading"
        />
        <label class="inline-check">
          <input v-model="fwUploadForm.publish" type="checkbox" :disabled="fwUploading" />
          <span>上传后立即发布</span>
        </label>
        <a-upload
          :show-upload-list="false"
          accept=".zip,.bin,.hex,.json"
          :custom-request="handleUploadFirmware"
          :disabled="fwUploading"
        >
          <a-button type="primary" data-aux-fw-upload :loading="fwUploading">上传 CH552 固件</a-button>
        </a-upload>
      </div>

      <a-alert v-if="fwError" type="error" show-icon :message="fwError" class="panel-alert" />

      <a-table
        bordered
        size="small"
        row-key="id"
        :columns="fwColumns"
        :data-source="firmwareVersions"
        :loading="fwLoading"
        :pagination="{ pageSize: 10, hideOnSinglePage: true }"
        :scroll="{ x: 920 }"
        :locale="{ emptyText: '尚未上传自定义固件版本（当前使用镜像内置 CH552 固件）' }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'version'">
            <strong>{{ record.version }}</strong>
            <a-tag v-if="record.isCurrent" color="green" style="margin-left: 6px">当前发布</a-tag>
          </template>
          <template v-else-if="column.key === 'segments'">
            Boot0 v{{ record.boot0Version }} (ABI {{ record.boot0Abi }}) / OnlyA v{{ record.appVersion }} / Copier v{{ record.copierVersion }}
          </template>
          <template v-else-if="column.key === 'sha256'">
            <code>{{ (record.fullSha256 || '').slice(0, 16) }}…</code>
          </template>
          <template v-else-if="column.key === 'createdAt'">
            {{ formatDateTime(record.createdAt) }}
          </template>
          <template v-else-if="column.key === 'actions'">
            <a-space size="small">
              <a-button
                v-if="!record.isCurrent"
                type="link"
                size="small"
                :loading="fwBusyId === record.id"
                @click="handlePublishFirmware(record)"
              >设为当前版本</a-button>
              <a-popconfirm
                title="删除此固件版本？"
                ok-text="删除"
                cancel-text="取消"
                @confirm="handleDeleteFirmware(record)"
              >
                <a-button type="link" size="small" danger :loading="fwBusyId === record.id">删除</a-button>
              </a-popconfirm>
            </a-space>
          </template>
        </template>
      </a-table>
    </ConsolePanel>

    <!-- 5. TikuBootstrap 原生启动器发布管理 -->
    <ConsolePanel
      title="TikuBootstrap 原生启动器发布管理（Win7 RTM–Win11）"
      description="管理新版脚本 Stage 0 下发的 TikuBootstrap-x64.exe / TikuBootstrap-x86.exe 与 Ed25519 自更新签名清单。"
    >
      <a-alert v-if="bootstrapError" type="error" show-icon :message="bootstrapError" class="panel-alert" />
      <div class="bootstrap-grid">
        <div class="bootstrap-card">
          <strong>x64 启动器</strong>
          <div class="sub-hint">文件：<code>{{ bootstrapCatalog.x64?.filename || 'TikuBootstrap-x64.exe' }}</code></div>
          <div class="sub-hint">版本：<code>{{ bootstrapCatalog.x64?.version || bootstrapCatalog.version }}</code></div>
          <div class="sub-hint">SHA-256：<code>{{ bootstrapCatalog.x64?.sha256 || '未上传（未锁定哈希）' }}</code></div>
          <a-upload
            :show-upload-list="false"
            accept=".exe,.msi"
            :custom-request="(req) => handleUploadBootstrap('x64', req)"
            :disabled="bootstrapUploading"
          >
            <a-button size="small" :loading="bootstrapUploading">上传 TikuBootstrap-x64.exe</a-button>
          </a-upload>
        </div>
        <div class="bootstrap-card">
          <strong>x86 启动器（32 位 Win7/Win10）</strong>
          <div class="sub-hint">文件：<code>{{ bootstrapCatalog.x86?.filename || 'TikuBootstrap-x86.exe' }}</code></div>
          <div class="sub-hint">版本：<code>{{ bootstrapCatalog.x86?.version || bootstrapCatalog.version }}</code></div>
          <div class="sub-hint">SHA-256：<code>{{ bootstrapCatalog.x86?.sha256 || '未上传（未锁定哈希）' }}</code></div>
          <a-upload
            :show-upload-list="false"
            accept=".exe,.msi"
            :custom-request="(req) => handleUploadBootstrap('x86', req)"
            :disabled="bootstrapUploading"
          >
            <a-button size="small" :loading="bootstrapUploading">上传 TikuBootstrap-x86.exe</a-button>
          </a-upload>
        </div>
      </div>

      <div class="bootstrap-form">
        <a-input v-model:value="bootstrapCatalog.version" addon-before="版本号" placeholder="1.0.0" style="width: 200px" />
        <a-select
          v-model:value="bootstrapCatalog.channel"
          style="width: 130px"
          :options="[{ value: 'stable', label: 'stable' }, { value: 'beta', label: 'beta' }]"
        />
        <a-input v-model:value="bootstrapCatalog.minVersion" addon-before="最低版本" placeholder="可选" style="width: 200px" />
        <a-input v-model:value="bootstrapCatalog.manifestSig" addon-before="Ed25519 签名" placeholder="manifest.json.sig（Base64）" style="flex: 1 1 280px" />
        <a-button type="primary" :loading="bootstrapSaving" @click="saveBootstrapCatalog">保存启动器目录</a-button>
      </div>
    </ConsolePanel>

    <!-- 登记 / 编辑设备弹窗 -->
    <a-modal
      :open="deviceModalOpen"
      :title="editingDevice ? '编辑辅助设备' : '登记 CH552 辅助设备'"
      ok-text="保存"
      cancel-text="取消"
      :confirm-loading="deviceSaving"
      @ok="submitDeviceModal"
      @cancel="closeDeviceModal"
    >
      <a-alert
        v-if="deviceModalNotice"
        type="info"
        show-icon
        :message="deviceModalNotice"
        class="panel-alert"
        data-aux-modal-existing-notice
      />
      <a-form layout="vertical">
        <a-form-item label="芯片唯一 ID（SN，8 位十六进制）" required>
          <a-input
            v-model:value="deviceForm.sn"
            maxlength="8"
            placeholder="例如 1A2B3C4D"
            :disabled="Boolean(editingDevice)"
            data-aux-modal-sn
            @update:value="handleModalSnInput"
            @blur="checkModalExistingSn(deviceForm.sn)"
          />
        </a-form-item>
        <a-form-item label="授权状态" required>
          <a-radio-group v-model:value="deviceForm.status" data-aux-modal-status>
            <a-radio value="normal">普通</a-radio>
            <a-radio value="whitelist">白名单</a-radio>
            <a-radio value="blacklist">黑名单</a-radio>
          </a-radio-group>
        </a-form-item>
        <a-form-item label="设备标签">
          <a-input v-model:value="deviceForm.label" maxlength="64" placeholder="例如：测试机 #1" />
        </a-form-item>
        <a-form-item label="备注">
          <a-textarea v-model:value="deviceForm.remark" :rows="2" maxlength="255" placeholder="可选备注信息" />
        </a-form-item>
      </a-form>
    </a-modal>
  </div>
</template>

<script setup>
import { computed, inject, onMounted, reactive, ref } from 'vue'
import { routerKey } from 'vue-router'
import { message } from 'ant-design-vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import {
  createAuxDevice,
  deleteAuxDevice,
  deleteAuxFirmwareVersion,
  getAuxDevicePolicy,
  getScriptBootstrapReleases,
  listAuxDevices,
  listAuxDeviceUsageLogs,
  listAuxFirmwareVersions,
  publishAuxFirmwareVersion,
  updateAuxDevice,
  updateAuxDevicePolicy,
  updateScriptBootstrapReleases,
  uploadAuxFirmwareVersion,
  uploadScriptBootstrapArtifact,
} from '@/api/AuxDeviceApi'
import { readCh552DeviceSn } from '@/utils/hidKeyboardUpdater.mjs'

const props = defineProps({
  canAct: { type: Function, default: () => true },
})

const router = inject(routerKey, null)

const deviceStatusFilterOptions = [
  { value: '', label: '全部状态' },
  { value: 'whitelist', label: '白名单' },
  { value: 'blacklist', label: '黑名单' },
  { value: 'normal', label: '普通' },
]

const deviceColumns = [
  { title: '芯片 SN', key: 'sn', dataIndex: 'sn', width: 120 },
  { title: '授权状态', key: 'status', dataIndex: 'status', width: 96 },
  { title: '设备标签', dataIndex: 'label', width: 140 },
  { title: '最近固件版本', key: 'versions', width: 220 },
  { title: '最近烧录用户', key: 'lastFlashUser', width: 130 },
  { title: '最近在线', key: 'lastSeenAt', width: 165 },
  { title: '操作', key: 'actions', width: 240 },
]

const usageColumns = [
  { title: '检测时间', key: 'detectedAt', width: 165 },
  { title: '芯片 SN', key: 'sn', width: 185 },
  { title: '关联用户', key: 'user', width: 140 },
  { title: '关联脚本', key: 'script', width: 170 },
  { title: '上报来源', key: 'source', width: 120 },
  { title: '启动 ID', dataIndex: 'launchId', width: 170, ellipsis: true },
  { title: '日志联动', key: 'link', width: 110 },
]

const fwColumns = [
  { title: '版本', key: 'version', width: 160 },
  { title: '文件名', dataIndex: 'filename', width: 170, ellipsis: true },
  { title: '固件段信息', key: 'segments', width: 240 },
  { title: 'SHA-256', key: 'sha256', width: 140 },
  { title: '上传时间', key: 'createdAt', width: 160 },
  { title: '操作', key: 'actions', width: 160 },
]

// Policy
const authMode = ref('blacklist_only')
const savedAuthMode = ref('blacklist_only')
const policyLoading = ref(false)
const policySaving = ref(false)
const policyError = ref('')

// Devices
const devices = ref([])
const devicesTotal = ref(0)
const devicesPage = ref(1)
const devicesLoading = ref(false)
const devicesError = ref('')
const readingSn = ref(false)
const deviceFilter = reactive({ keyword: '', status: '' })
const deviceModalOpen = ref(false)
const editingDevice = ref(null)
const deviceModalNotice = ref('')
const deviceSaving = ref(false)
const deviceForm = reactive({ sn: '', status: 'normal', label: '', remark: '' })
let snLookupTicket = 0

// Usage logs
const usageLogs = ref([])
const usageTotal = ref(0)
const usagePage = ref(1)
const usageLoading = ref(false)
const usageError = ref('')
const usageFilter = reactive({ sn: '', userId: '', scriptId: '' })

// CH552 firmware
const firmwareVersions = ref([])
const currentFirmware = ref(null)
const fwLoading = ref(false)
const fwUploading = ref(false)
const fwBusyId = ref(null)
const fwError = ref('')
const fwUploadForm = reactive({ version: '', remark: '', publish: true })

// TikuBootstrap catalog
const bootstrapCatalog = reactive({
  version: '1.0.0',
  channel: 'stable',
  minVersion: '',
  manifestSig: '',
  notes: '',
  x64: null,
  x86: null,
})
const bootstrapSaving = ref(false)
const bootstrapUploading = ref(false)
const bootstrapError = ref('')

const devicePagination = computed(() => ({
  current: devicesPage.value,
  pageSize: 20,
  total: devicesTotal.value,
  showSizeChanger: false,
}))

const usagePagination = computed(() => ({
  current: usagePage.value,
  pageSize: 20,
  total: usageTotal.value,
  showSizeChanger: false,
}))

function formatDateTime(value) {
  if (!value) return '—'
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString('zh-CN', { hour12: false })
}

function statusLabel(status) {
  return ({ whitelist: '白名单', blacklist: '黑名单', normal: '普通' })[status] || status || '普通'
}

function statusTagColor(status) {
  return ({ whitelist: 'green', blacklist: 'red', normal: 'default' })[status] || 'default'
}

function usageSourceLabel(source) {
  return ({
    activate: '脚本激活',
    diagnostic_run_log: '诊断日志',
    bootstrap_v2: '启动器兑换',
  })[source] || source || '未知'
}

async function loadPolicy() {
  if (!props.canAct()) return
  policyLoading.value = true
  policyError.value = ''
  try {
    const res = await getAuxDevicePolicy()
    if (res?.status !== 200 || !res.data?.authMode) throw new Error('读取失败')
    authMode.value = res.data.authMode
    savedAuthMode.value = res.data.authMode
  } catch {
    policyError.value = '读取辅助设备授权策略失败，请重试。'
  } finally {
    policyLoading.value = false
  }
}

async function savePolicy() {
  if (!props.canAct() || policySaving.value) return
  policySaving.value = true
  policyError.value = ''
  try {
    const res = await updateAuxDevicePolicy(authMode.value)
    if (res?.status !== 200 || !res.data?.authMode) {
      throw new Error(res?.data?.message || '保存失败')
    }
    authMode.value = res.data.authMode
    savedAuthMode.value = res.data.authMode
    message.success('辅助设备授权模式已更新')
  } catch (err) {
    policyError.value = err?.message || '保存授权模式失败，请重试。'
  } finally {
    policySaving.value = false
  }
}

async function loadDevices(page = devicesPage.value) {
  if (!props.canAct()) return
  devicesPage.value = page
  devicesLoading.value = true
  devicesError.value = ''
  try {
    const res = await listAuxDevices({
      page,
      size: 20,
      ...(deviceFilter.keyword ? { keyword: deviceFilter.keyword } : {}),
      ...(deviceFilter.status ? { status: deviceFilter.status } : {}),
    })
    if (res?.status !== 200 || !Array.isArray(res.data?.items)) throw new Error()
    devices.value = res.data.items
    devicesTotal.value = Number(res.data.total) || 0
    if (res.data.policy?.authMode) {
      authMode.value = res.data.policy.authMode
      savedAuthMode.value = res.data.policy.authMode
    }
  } catch {
    devicesError.value = '读取辅助设备清单失败，请重试。'
  } finally {
    devicesLoading.value = false
  }
}

function onDeviceTableChange(pager) {
  void loadDevices(pager.current || 1)
}

const EXISTING_SN_NOTICE = '该芯片 SN 已登记，已回显当前状态避免误覆盖'

function normalizeAuxSn(value) {
  return String(value || '').trim().toUpperCase()
}

async function findRegisteredDeviceBySn(rawSn) {
  const sn = normalizeAuxSn(rawSn)
  if (!/^[0-9A-F]{8}$/.test(sn)) return { device: null, failed: false }
  const local = devices.value.find(item => normalizeAuxSn(item?.sn) === sn)
  if (local) return { device: local, failed: false }
  try {
    const res = await listAuxDevices({ keyword: sn, size: 20 })
    if (res?.status !== 200 || !Array.isArray(res.data?.items)) {
      return { device: null, failed: true }
    }
    const matched = res.data.items.find(item => normalizeAuxSn(item?.sn) === sn) || null
    return { device: matched, failed: false }
  } catch {
    return { device: null, failed: true }
  }
}

function openDeviceModal(record = null, notice = '') {
  snLookupTicket++
  editingDevice.value = record
  deviceModalNotice.value = notice
  deviceForm.sn = record?.sn || ''
  deviceForm.status = record?.status || 'normal'
  deviceForm.label = record?.label || ''
  deviceForm.remark = record?.remark || ''
  deviceModalOpen.value = true
}

function closeDeviceModal() {
  snLookupTicket++
  deviceModalOpen.value = false
  deviceModalNotice.value = ''
}

function handleModalSnInput(value) {
  if (editingDevice.value) return
  if (/^[0-9A-F]{8}$/.test(normalizeAuxSn(value))) {
    void checkModalExistingSn(value)
  }
}

async function checkModalExistingSn(rawSn) {
  if (!props.canAct() || !deviceModalOpen.value || editingDevice.value) return
  const sn = normalizeAuxSn(rawSn)
  if (!/^[0-9A-F]{8}$/.test(sn)) return
  const ticket = ++snLookupTicket
  const { device: existing } = await findRegisteredDeviceBySn(sn)
  if (ticket !== snLookupTicket || !deviceModalOpen.value || editingDevice.value) return
  if (normalizeAuxSn(deviceForm.sn) !== sn) return
  if (existing) {
    openDeviceModal(existing, EXISTING_SN_NOTICE)
    message.info(EXISTING_SN_NOTICE)
  }
}

async function handleReadHardwareSn() {
  if (!props.canAct() || readingSn.value) return
  readingSn.value = true
  try {
    const info = await readCh552DeviceSn()
    const sn = normalizeAuxSn(info?.sn)
    message.success(`已读取 CH552 芯片 SN：${sn}`)
    const { device: existing, failed } = await findRegisteredDeviceBySn(sn)
    if (existing) {
      openDeviceModal(existing, EXISTING_SN_NOTICE)
      message.info(EXISTING_SN_NOTICE)
      return
    }
    if (failed) {
      message.error('核验该芯片 SN 是否已登记失败，请刷新设备清单后重试')
      return
    }
    snLookupTicket++
    editingDevice.value = null
    deviceModalNotice.value = ''
    deviceForm.sn = sn
    deviceForm.status = savedAuthMode.value === 'whitelist_only' ? 'whitelist' : 'normal'
    deviceForm.label = ''
    deviceForm.remark = `Boot0 v${info.boot0Version} / OnlyA v${info.appVersion}`
    deviceModalOpen.value = true
  } catch (err) {
    message.error(err?.message || '读取 CH552 SN 失败')
  } finally {
    readingSn.value = false
  }
}

async function submitDeviceModal() {
  if (!props.canAct() || deviceSaving.value) return
  const sn = normalizeAuxSn(deviceForm.sn)
  if (!/^[0-9A-F]{8}$/.test(sn)) {
    message.warning('芯片 SN 须为 8 位十六进制字符（如 1A2B3C4D）')
    return
  }
  snLookupTicket++
  deviceSaving.value = true
  try {
    if (!editingDevice.value) {
      const { device: existing, failed } = await findRegisteredDeviceBySn(sn)
      if (failed) {
        message.error('校验芯片 SN 是否已登记失败，请重试')
        return
      }
      if (existing) {
        openDeviceModal(existing, EXISTING_SN_NOTICE)
        message.warning(EXISTING_SN_NOTICE)
        return
      }
    }
    const isEditing = Boolean(editingDevice.value)
    const payload = {
      sn,
      status: deviceForm.status,
      label: String(deviceForm.label || '').trim(),
      remark: String(deviceForm.remark || '').trim(),
    }
    const res = isEditing
      ? await updateAuxDevice(editingDevice.value.id, payload)
      : await createAuxDevice(payload)
    if (res?.status !== 200) {
      message.error(res?.data?.message || '保存辅助设备失败')
      return
    }
    closeDeviceModal()
    message.success(isEditing ? '辅助设备已更新' : '辅助设备已登记')
    void loadDevices(devicesPage.value)
  } catch {
    message.error('保存辅助设备失败，请重试')
  } finally {
    deviceSaving.value = false
  }
}

async function quickChangeDeviceStatus(record, nextStatus) {
  if (!props.canAct()) return
  try {
    const res = await updateAuxDevice(record.id, {
      status: nextStatus,
      label: record.label || '',
      remark: record.remark || '',
    })
    if (res?.status !== 200) {
      message.error(res?.data?.message || '更新状态失败')
      return
    }
    message.success(`设备 ${record.sn} 已更新为${statusLabel(nextStatus)}`)
    void loadDevices(devicesPage.value)
  } catch {
    message.error('更新状态失败，请重试')
  }
}

async function handleDeleteDevice(record) {
  if (!props.canAct()) return
  try {
    const res = await deleteAuxDevice(record.id)
    if (res?.status !== 204 && res?.status !== 200) {
      message.error(res?.data?.message || '删除设备失败')
      return
    }
    message.success(`设备 ${record.sn} 已删除`)
    void loadDevices(devicesPage.value)
  } catch {
    message.error('删除设备失败，请重试')
  }
}

async function loadUsageLogs(page = usagePage.value) {
  if (!props.canAct()) return
  usagePage.value = page
  usageLoading.value = true
  usageError.value = ''
  try {
    const res = await listAuxDeviceUsageLogs({
      page,
      size: 20,
      ...(usageFilter.sn ? { sn: usageFilter.sn.trim().toUpperCase() } : {}),
      ...(usageFilter.userId ? { userId: usageFilter.userId.trim() } : {}),
      ...(usageFilter.scriptId ? { scriptId: usageFilter.scriptId.trim() } : {}),
    })
    if (res?.status !== 200 || !Array.isArray(res.data?.items)) throw new Error()
    usageLogs.value = res.data.items
    usageTotal.value = Number(res.data.total) || 0
  } catch {
    usageError.value = '读取辅助设备使用记录失败，请重试。'
  } finally {
    usageLoading.value = false
  }
}

function onUsageTableChange(pager) {
  void loadUsageLogs(pager.current || 1)
}

function jumpToExtensionLogs(sn) {
  if (!sn) return
  if (router?.push) {
    void router.push({ name: 'extension-logs', query: { aux_device_sn: sn } })
  }
}

async function loadFirmwareVersions() {
  if (!props.canAct()) return
  fwLoading.value = true
  fwError.value = ''
  try {
    const res = await listAuxFirmwareVersions()
    if (res?.status !== 200) throw new Error()
    firmwareVersions.value = Array.isArray(res.data?.items) ? res.data.items : []
    currentFirmware.value = res.data?.current || null
  } catch {
    fwError.value = '读取 CH552 固件版本列表失败，请重试。'
  } finally {
    fwLoading.value = false
  }
}

async function handleUploadFirmware({ file, onSuccess, onError }) {
  if (!props.canAct() || fwUploading.value) return
  fwUploading.value = true
  fwError.value = ''
  try {
    const res = await uploadAuxFirmwareVersion(file, {
      version: fwUploadForm.version.trim(),
      remark: fwUploadForm.remark.trim(),
      publish: fwUploadForm.publish,
    })
    if (res?.status !== 200) {
      const msg = res?.data?.message || '上传并解析 CH552 固件失败'
      fwError.value = msg
      onError?.(new Error(msg))
      return
    }
    fwUploadForm.version = ''
    fwUploadForm.remark = ''
    message.success(fwUploadForm.publish ? 'CH552 固件已解析并发布为当前版本' : 'CH552 固件已上传保存')
    onSuccess?.(res.data)
    void loadFirmwareVersions()
  } catch (err) {
    const msg = err?.response?.data?.message || '上传 CH552 固件失败'
    fwError.value = msg
    onError?.(new Error(msg))
  } finally {
    fwUploading.value = false
  }
}

async function handlePublishFirmware(record) {
  if (!props.canAct() || fwBusyId.value) return
  fwBusyId.value = record.id
  try {
    const res = await publishAuxFirmwareVersion(record.id)
    if (res?.status !== 200) {
      message.error(res?.data?.message || '发布固件版本失败')
      return
    }
    message.success(`已发布 CH552 固件 v${record.version}`)
    void loadFirmwareVersions()
  } catch {
    message.error('发布固件版本失败')
  } finally {
    fwBusyId.value = null
  }
}

async function handleDeleteFirmware(record) {
  if (!props.canAct() || fwBusyId.value) return
  fwBusyId.value = record.id
  try {
    const res = await deleteAuxFirmwareVersion(record.id)
    if (res?.status !== 204 && res?.status !== 200) {
      message.error(res?.data?.message || '删除固件版本失败')
      return
    }
    message.success('固件版本已删除')
    void loadFirmwareVersions()
  } catch {
    message.error('删除固件版本失败')
  } finally {
    fwBusyId.value = null
  }
}

async function loadBootstrapCatalog() {
  if (!props.canAct()) return
  bootstrapError.value = ''
  try {
    const res = await getScriptBootstrapReleases()
    if (res?.status !== 200 || !res.data) throw new Error()
    Object.assign(bootstrapCatalog, {
      version: res.data.version || '1.0.0',
      channel: res.data.channel || 'stable',
      minVersion: res.data.minVersion || '',
      manifestSig: res.data.manifestSig || '',
      notes: res.data.notes || '',
      x64: res.data.x64 || null,
      x86: res.data.x86 || null,
    })
  } catch {
    bootstrapError.value = '读取 TikuBootstrap 发布目录失败。'
  }
}

async function handleUploadBootstrap(arch, { file, onSuccess, onError }) {
  if (!props.canAct() || bootstrapUploading.value) return
  bootstrapUploading.value = true
  bootstrapError.value = ''
  try {
    const res = await uploadScriptBootstrapArtifact(file, {
      arch,
      version: String(bootstrapCatalog.version || '1.0.0').trim(),
    })
    if (res?.status !== 200) {
      const msg = res?.data?.message || `上传 ${arch} 启动器失败`
      bootstrapError.value = msg
      onError?.(new Error(msg))
      return
    }
    Object.assign(bootstrapCatalog, res.data)
    message.success(`TikuBootstrap (${arch}) 已上传并自动更新 SHA-256`)
    onSuccess?.(res.data)
  } catch (err) {
    const msg = err?.response?.data?.message || `上传 ${arch} 启动器失败`
    bootstrapError.value = msg
    onError?.(new Error(msg))
  } finally {
    bootstrapUploading.value = false
  }
}

async function saveBootstrapCatalog() {
  if (!props.canAct() || bootstrapSaving.value) return
  bootstrapSaving.value = true
  bootstrapError.value = ''
  try {
    const res = await updateScriptBootstrapReleases({
      version: bootstrapCatalog.version,
      channel: bootstrapCatalog.channel,
      minVersion: bootstrapCatalog.minVersion,
      manifestSig: bootstrapCatalog.manifestSig,
      notes: bootstrapCatalog.notes,
      x64: bootstrapCatalog.x64,
      x86: bootstrapCatalog.x86,
    })
    if (res?.status !== 200) {
      bootstrapError.value = res?.data?.message || '保存启动器发布目录失败'
      return
    }
    Object.assign(bootstrapCatalog, res.data)
    message.success('TikuBootstrap 启动器发布目录已保存')
  } catch {
    bootstrapError.value = '保存启动器发布目录失败'
  } finally {
    bootstrapSaving.value = false
  }
}

onMounted(() => {
  void loadPolicy()
  void loadDevices(1)
  void loadUsageLogs(1)
  void loadFirmwareVersions()
  void loadBootstrapCatalog()
})
</script>

<style scoped>
.aux-device-panel { display: flex; flex-direction: column; gap: var(--section-gap, 16px); min-width: 0; }
.panel-alert { margin-bottom: 12px; }
.policy-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
.toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 12px; }
.mono-sn { font-family: var(--console-mono, monospace); font-weight: 600; }
.sub-hint { font-size: 12px; color: var(--console-muted); line-height: 1.5; overflow-wrap: anywhere; }
.current-fw-banner {
  padding: 10px 12px;
  margin-bottom: 12px;
  border-radius: var(--radius-control, 8px);
  border: 1px solid var(--console-border);
  background: var(--console-surface-muted);
  display: grid;
  gap: 4px;
}
.inline-check { display: inline-flex; align-items: center; gap: 6px; font-size: 13px; cursor: pointer; }
.bootstrap-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; margin-bottom: 12px; }
.bootstrap-card {
  display: grid;
  gap: 6px;
  padding: 12px;
  border: 1px solid var(--console-border);
  border-radius: var(--radius-control, 8px);
  background: var(--console-surface-muted);
}
.bootstrap-form { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
@media (max-width: 720px) {
  .bootstrap-grid { grid-template-columns: minmax(0, 1fr); }
}
</style>
