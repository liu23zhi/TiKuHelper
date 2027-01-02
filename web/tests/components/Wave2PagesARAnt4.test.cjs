/* Wave 2A (Pages A–R) targeted regression tests.
 * Uses real Vue 3 + Ant Design Vue 4 + currentUser helpers under jsdom;
 * only API modules, Swal, axios adapter, and global fetch are synthetic.
 */
const { test, after, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')

const root = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
process.env.NODE_PATH = [path.join(root, 'node_modules'), process.env.NODE_PATH].filter(Boolean).join(path.delimiter)
Module._initPaths()
require(process.env.UI_TEST_HELPER || path.join(root, 'tests/helpers/vue-dom.cjs'))
globalThis.getComputedStyle = window.getComputedStyle

const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')
const user = require(path.join(root, 'src/utils/currentUser.js'))
const aiHelpers = require(path.join(root, 'src/utils/aiSearchConfigHelpers.mjs'))

const ADMIN_A = { id: 81001, role: 'admin', status: 'enabled', username: 'SYNTHETIC_ADMIN_A', balance: 5 }
const ADMIN_B = { id: 81002, role: 'admin', status: 'enabled', username: 'SYNTHETIC_ADMIN_B', balance: 8 }
const USER_A = { id: 82001, role: 'user', status: 'enabled', username: 'SYNTHETIC_USER_A', nickname: 'NickA', balance: 1 }
const USER_B = { id: 82002, role: 'user', status: 'enabled', username: 'SYNTHETIC_USER_B', nickname: 'NickB', balance: 2 }

const ok = data => ({ status: 200, data })
const deferred = () => {
  let resolve, reject
  const promise = new Promise((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}
const settle = async (rounds = 4) => {
  for (let i = 0; i < rounds; i += 1) {
    await flushPromises()
    await nextTick()
  }
}

const notices = []
for (const level of ['success', 'error', 'warning', 'info']) {
  const original = Antd.message[level].bind(Antd.message)
  Antd.message[level] = (...args) => {
    notices.push({ level, text: String(args[0]?.content ?? args[0] ?? '') })
    return original(...args)
  }
}

const mockModules = {}
function installMock(relPath, defaultImpl) {
  const fullPath = path.join(root, relPath)
  const state = { ...defaultImpl }
  const exportsObj = {}
  for (const key of Object.keys(defaultImpl)) {
    if (typeof defaultImpl[key] === 'function') {
      exportsObj[key] = (...args) => state[key](...args)
    } else {
      Object.defineProperty(exportsObj, key, { enumerable: true, get: () => state[key] })
    }
  }
  const mod = new Module(fullPath)
  mod.loaded = true
  mod.exports = exportsObj
  require.cache[fullPath] = mod
  mockModules[relPath] = { state, defaults: { ...defaultImpl } }
  return state
}

// Install lightweight stub modules before loading target pages.
const swalMock = {
  fire: () => Promise.resolve({ isConfirmed: true }),
  getPopup: () => null,
  close: () => {},
}
{
  const swalPath = require.resolve('sweetalert2', { paths: [root] })
  const mod = new Module(swalPath)
  mod.loaded = true
  mod.exports = {
    default: {
      fire: (...args) => swalMock.fire(...args),
      getPopup: () => swalMock.getPopup(),
      close: () => swalMock.close(),
    },
    fire: (...args) => swalMock.fire(...args),
    getPopup: () => swalMock.getPopup(),
    close: () => swalMock.close(),
  }
  require.cache[swalPath] = mod
}

const tikuApi = installMock('src/api/TikuComponentApi.js', {
  getAISearchConfig: () => Promise.resolve(ok({})),
  getAISearchModels: () => Promise.resolve(ok({ models: [] })),
  updateAISearchConfig: () => Promise.resolve(ok({})),
  getAIModelPrices: () => Promise.resolve(ok([])),
  getUAPISearchEngines: () => Promise.resolve(ok({})),
  getUAPIUsageStatus: () => Promise.resolve(ok({})),
  getAIOCRCacheStatus: () => Promise.resolve(ok({ configured: false, entries: 0 })),
  createAIModelPrice: () => Promise.resolve(ok({})),
  updateAIModelPrice: () => Promise.resolve(ok({})),
  deleteAIModelPrice: () => Promise.resolve(ok({})),
  resetAIModelPrices: () => Promise.resolve(ok({})),
  getBillingRecords: () => Promise.resolve(ok({ data: [], total: 0, page: 1, pageSize: 10, summary: { currentPageAmount: 0, totalAmount: 0 } })),
  getBillingRecordsSummary: () => Promise.resolve(ok({ totalAmount: 0, totalCacheHitRate: null })),
  getIpLocations: () => Promise.resolve(ok({ data: [] })),
  getMyLocations: () => Promise.resolve(ok({ data: [] })),
  updateBillingStatementVisibility: () => Promise.resolve(ok({})),
  getLogList: () => Promise.resolve(ok({ data: [], total: 0, page: 1, pageSize: 10 })),
  getLogSensitiveOriginal: () => Promise.resolve(ok({})),
  getLocationCacheList: () => Promise.resolve(ok({ data: [], total: 0, page: 1, pageSize: 20, configured: true })),
  manualLookupLocationCache: () => Promise.resolve(ok({ configured: true })),
  refreshLocationCache: () => Promise.resolve(ok({ configured: true })),
  refreshLocationCacheBatch: () => Promise.resolve(ok({ configured: true })),
  deleteLocationCache: () => Promise.resolve(ok({})),
  deleteLocationCacheBatch: () => Promise.resolve(ok({ deleted: 0 })),
  listMyDevices: () => Promise.resolve(ok({ data: { schemaReady: true, devices: [] } })),
  getMyDeviceExpiry: () => Promise.resolve(ok({ data: { days: 7, maxDays: 30, allowDisable: true } })),
  updateMyDeviceExpiry: days => Promise.resolve(ok({ data: { days, maxDays: 30, allowDisable: true } })),
  renameMyDevice: () => Promise.resolve(ok({})),
  removeMyDevice: () => Promise.resolve(ok({})),
  deleteMyRemovedDevice: () => Promise.resolve(ok({})),
  blockMyDevice: () => Promise.resolve(ok({})),
  unblockMyDevice: () => Promise.resolve(ok({})),
  getCurrentUser: () => Promise.resolve(ok(USER_A)),
  getPublicRegisterStatus: () => Promise.resolve(ok({ smsLoginEnabled: false, wechatLoginEnabled: false, captchaProvider: 'local' })),
  updateCurrentUserProfile: data => Promise.resolve(ok({ ...USER_A, ...data })),
  updateCurrentUserPhone: () => Promise.resolve(ok(USER_A)),
  unbindCurrentUserWechat: () => Promise.resolve(ok(USER_A)),
  sendCurrentUserPhoneChangeSMSCode: () => Promise.resolve(ok({})),
  createCaptchaChallenge: () => Promise.resolve(ok({})),
  verifyCaptchaChallenge: () => Promise.resolve(ok({})),
  verifyRemoteCaptcha: () => Promise.resolve(ok({})),
  createWechatLoginQRCode: () => Promise.resolve(ok({})),
  getWechatLoginStatus: () => Promise.resolve(ok({})),
  bindCurrentUserWechatByCode: () => Promise.resolve(ok(USER_A)),
  bindCurrentUserWechatByToken: () => Promise.resolve(ok(USER_A)),
  getRechargeOrders: () => Promise.resolve(ok({ data: [], total: 0, page: 1, pageSize: 10, summary: { totalAmount: 0, currentPageAmount: 0 } })),
  updateRechargeOrderStatus: () => Promise.resolve(ok({ message: '已保存' })),
  getMyUserLevel: () => Promise.resolve(ok({ data: { deviceLimit: 3 } })),
  createQuestions: () => Promise.resolve(ok({})),
  getAccessTokens: () => Promise.resolve(ok({ items: [], hasNext: false })),
  getAccessTokensSummary: () => Promise.resolve(ok({ total: 0, enabledCount: 0, disabledCount: 0, totalAmountUsed: 0 })),
  createAccessToken: () => Promise.resolve(ok({})),
  updateAccessToken: () => Promise.resolve(ok({})),
  deleteAccessToken: () => Promise.resolve(ok({})),
  resetAccessTokenQuota: () => Promise.resolve(ok({})),
  getAIOCRCacheEntries: () => Promise.resolve(ok({ data: [], total: 0, page: 1, pageSize: 20, configured: true })),
  getAIOCRCacheImage: () => Promise.resolve(ok(null)),
  deleteAIOCRCacheBatch: () => Promise.resolve(ok({})),
  testAIToolCall: () => Promise.resolve(ok({ success: true })),
  login: () => Promise.resolve(ok({})),
  adminLogin: () => Promise.resolve(ok({})),
  getAdminLoginSettings: () => Promise.resolve(ok({ siteName: '题库', captchaProvider: 'local' })),
  checkUserSession: () => Promise.resolve(ok(ADMIN_A)),
  loginBySMS: () => Promise.resolve(ok({})),
  sendPublicSMSCode: () => Promise.resolve(ok({})),
  loginWechatByCode: () => Promise.resolve(ok({})),
})

installMock('src/api/UserLevelApi.js', {
  getMyUserLevel: () => Promise.resolve(ok({ data: { deviceLimit: 3 } })),
})

const extUpdateApi = installMock('src/api/ExtensionUpdateApi.js', {
  getExtensionUpdateConfig: () => Promise.resolve(ok({ config: { autoUpdate: false, intervalMinutes: 60, edgeId: '', chromeId: '' }, sources: [] })),
  saveExtensionUpdateConfig: () => Promise.resolve(ok({})),
  refreshExtensionUpdate: () => Promise.resolve(ok({})),
  getExtensionTest: () => Promise.resolve(ok({ enabled: false, release: null })),
  uploadExtensionTest: () => Promise.resolve(ok({ enabled: false, release: null })),
  setExtensionTestEnabled: () => Promise.resolve(ok({ enabled: false, release: null })),
  deleteExtensionTest: () => Promise.resolve(ok({ enabled: false, release: null })),
})

installMock('src/api/api.js', {
  parseFile: () => Promise.resolve({ status: 200, paper: [] }),
  reParseFile: () => Promise.resolve({ status: 200, paper: [] }),
})

installMock('src/utils/captchaDialog.mjs', {
  ensureAuthCaptchaToken: ({ targetForm }) => {
    if (targetForm) targetForm.captchaToken = 'tok1'
    return Promise.resolve('tok1')
  },
})

const ipSegApi = installMock('src/api/IpSegmentApi.js', {
  getIPSegments: () => Promise.resolve(ok({ items: [], total: 0, summary: { segmentCount: 0, coveredAddresses: 0, asnCount: 0 } })),
  lookupIPSegment: () => Promise.resolve(ok({ found: false })),
  deleteIPSegment: () => Promise.resolve(ok({})),
  batchDeleteIPSegments: () => Promise.resolve(ok({ deleted: 0 })),
  refreshIPSegment: () => Promise.resolve(ok({})),
  syncIPSegmentsFromCache: () => Promise.resolve(ok({ scanned: 0, inserted: 0 })),
})

const blApi = installMock('src/api/BlacklistApi.js', {
  getBlacklistSwitch: () => Promise.resolve(ok({ blacklistEnabled: true })),
  setBlacklistSwitch: () => Promise.resolve(ok({ blacklistEnabled: true })),
  getBlacklistEntries: () => Promise.resolve(ok({ items: [], total: 0 })),
  createBlacklistEntry: () => Promise.resolve(ok({})),
  setBlacklistEntryEnabled: () => Promise.resolve(ok({})),
  deleteBlacklistEntry: () => Promise.resolve(ok({})),
  getBlacklistHits: () => Promise.resolve(ok({ items: [], total: 0 })),
})

const agreementApi = installMock('src/api/AgreementAdminApi.js', {
  listAgreementDrafts: () => Promise.resolve(ok([])),
  getAgreementDraft: () => Promise.resolve(ok({})),
  saveAgreementDraft: () => Promise.resolve(ok({})),
  deleteAgreementDraft: () => Promise.resolve(ok({})),
  deleteAgreementDrafts: () => Promise.resolve(ok([])),
  publishAgreementDraft: () => Promise.resolve(ok({})),
  listAgreementReleases: () => Promise.resolve(ok([])),
  getAgreementRelease: () => Promise.resolve(ok({})),
  copyAgreementReleaseToDraft: () => Promise.resolve(ok({})),
  listAgreementRecords: () => Promise.resolve(ok([])),
  getAgreementContacts: () => Promise.resolve(ok({ channels: [] })),
  putAgreementContacts: channels => Promise.resolve(ok({ channels })),
  getDiagnosticAgreementTemplate: () => Promise.resolve(ok({})),
})

const statusApi = installMock('src/api/AdminServiceStatusApi.js', {
  getAdminServiceStatus: () => Promise.resolve(ok({ schemaVersion: 1, summary: { windowMinutes: 60, totalRequests: 0, successRequests: 0, failedRequests: 0, avgLatencyMs: 0, breakdown: {} }, points: [] })),
})

const archivedApi = installMock('src/api/ArchivedUserApi.js', {
  getArchivedUsers: () => Promise.resolve(ok({ data: [], total: 0 })),
  getArchivedUserDetail: () => Promise.resolve(ok({ data: null, bindings: [] })),
  getArchivedUserIdentity: () => Promise.resolve(ok({})),
  restoreArchivedUser: () => Promise.resolve(ok({ data: { username: 'restored' } })),
})

const bindingApi = installMock('src/api/UserBindingApi.js', {
  BINDING_KINDS: ['wechat', 'phone'],
  normalizeBindingKind: kind => (['wechat', 'phone'].includes(String(kind || '').trim().toLowerCase()) ? String(kind).trim().toLowerCase() : ''),
  getAdminUserBindings: () => Promise.resolve(ok({ items: [], total: 0 })),
  getBindingHistory: () => Promise.resolve(ok({ items: [], total: 0 })),
  createBindingHistory: () => Promise.resolve(ok({})),
  voidBindingRecord: () => Promise.resolve(ok({})),
  revealBindingValue: () => Promise.resolve(ok({})),
})

const deviceAdminApi = installMock('src/api/DeviceAdminApi.js', {
  getAdminDevices: () => Promise.resolve(ok({ items: [], total: 0, revocationSupported: true })),
  unbindAdminDevice: () => Promise.resolve(ok({})),
  deleteAdminDevice: () => Promise.resolve(ok({})),
  banAdminDevice: () => Promise.resolve(ok({})),
  unbanAdminDevice: () => Promise.resolve(ok({})),
})

const extLogApi = installMock('src/api/ExtensionLogApi.js', {
  listExtensionLogs: () => Promise.resolve(ok({ entries: [] })),
  listDiagnosticReceipts: () => Promise.resolve(ok({ entries: [] })),
  exportDiagnosticReceipts: () => Promise.resolve(ok({})),
  listClientRunLogs: () => Promise.resolve(ok({ entries: [] })),
  getClientRunLog: () => Promise.resolve(ok({ text: '' })),
  getDiagnosticDeviceStatus: () => Promise.resolve(ok({})),
  getExtensionLogPolicy: () => Promise.resolve(ok({ enabled: true, retention_days: 7, max_gb: 10 })),
  saveExtensionLogPolicy: data => Promise.resolve(ok(data)),
})

const origAdapter = axios.defaults.adapter
let axiosHandler = async config => ({ status: 200, data: { data: {} }, config, headers: {} })
axios.defaults.adapter = config => axiosHandler(config)
after(() => {
  axios.defaults.adapter = origAdapter
})

// Load Vue pages after mocks are installed.
const loadVue = rel => { const mod = require(path.join(root, rel)); return mod?.default || mod }
const AISearchConfig = loadVue('src/pages/AISearchConfig/index.vue')
const IpSegment = loadVue('src/pages/IpSegment/index.vue')
const Blacklist = loadVue('src/pages/Blacklist/index.vue')
const MyDevices = loadVue('src/pages/MyDevices/index.vue')
const LocationCache = loadVue('src/pages/LocationCache/index.vue')
const LogList = loadVue('src/pages/LogList/index.vue')
const BillingRecordList = loadVue('src/pages/BillingRecordList/index.vue')
const AgreementAdmin = loadVue('src/pages/AgreementAdmin/index.vue')
const AgreementSupport = loadVue('src/pages/AgreementSupport/index.vue')
const AdminServiceStatus = loadVue('src/pages/AdminServiceStatus/index.vue')
const ArchivedUsers = loadVue('src/pages/ArchivedUsers/index.vue')
const BindingHistory = loadVue('src/pages/BindingHistory/index.vue')
const DeviceAdmin = loadVue('src/pages/DeviceAdmin/index.vue')
const ExtensionLogs = loadVue('src/pages/ExtensionLogs/index.vue')
const Profile = loadVue('src/pages/Profile/index.vue')
const RechargeOrderList = loadVue('src/pages/RechargeOrderList/index.vue')
const AccessTokenManagement = loadVue('src/pages/AccessTokenManagement/index.vue')
const ExtensionUpdates = loadVue('src/pages/ExtensionUpdates/index.vue')
const IntelligentImport = loadVue('src/pages/IntelligentImport/index.vue')
const Login = loadVue('src/pages/Login/index.vue')
const OCRCache = loadVue('src/pages/OCRCache/index.vue')

const wrappers = []
const origFetch = globalThis.fetch

async function mountPage(component, { routePath = '/test', routeName = 'test', meta = {}, extraRoutes = [], stubs = {} } = {}) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: routePath, name: routeName, meta, component },
      ...extraRoutes,
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  await router.push(routePath)
  await router.isReady()
  const w = mount(component, {
    attachTo: document.body,
    global: {
      plugins: [Antd, router],
      stubs: {
        AdminDataTransfer: { template: '<div class="stub-data-transfer" />' },
        SystemMetricsPanel: { template: '<div class="system-metrics-panel" />' },
        PortraitChart: { template: '<div class="stub-chart" />' },
        SearchStatusHistory: { template: '<div class="stub-history" />' },
        UserPortraitDialog: { template: '<span />' },
        ExamDiagnosticConsentPanel: { template: '<div />' },
        ...stubs,
      },
    },
  })
  wrappers.push(w)
  await settle()
  return { w, router }
}

afterEach(async () => {
  for (const w of wrappers.splice(0)) w.unmount()
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  await settle(2)
  document.body.replaceChildren()
  user.setStoredCurrentUser(null)
  notices.length = 0
  swalMock.fire = () => Promise.resolve({ isConfirmed: true })
  axiosHandler = async config => ({ status: 200, data: { data: {} }, config, headers: {} })
  globalThis.fetch = origFetch
  for (const { state, defaults } of Object.values(mockModules)) {
    Object.assign(state, defaults)
  }
})

// 1. AISearchConfig: lenient GET + read ticket guard + backend error messages
test('AISearchConfig lenient GET loads legacy compression config while keeping save strict, guards overlapping GETs, and surfaces backend errors', async () => {
  // Write-time validation remains strict.
  assert.throws(() => aiHelpers.buildAIContextCompressionSettings({ contextCompressionOrder: ['bad'] }))
  assert.throws(() => aiHelpers.buildAIContextCompressionSettings({ contextCompressionTriggerPercent: 10 }))

  user.setStoredCurrentUser(ADMIN_A)
  const firstGet = deferred()
  const secondGet = deferred()
  let getCount = 0
  tikuApi.getAISearchConfig = () => {
    getCount += 1
    return getCount === 1 ? firstGet.promise : secondGet.promise
  }
  tikuApi.updateAISearchConfig = () => Promise.resolve({ status: 400, message: '上游模型地址格式非法' })
  tikuApi.createAIModelPrice = () => Promise.resolve({ status: 409, data: { message: '该模型价格已存在' } })
  tikuApi.deleteAIModelPrice = () => Promise.resolve({ status: 400, message: '默认模型价格不可删除' })
  tikuApi.resetAIModelPrices = () => Promise.resolve({ status: 503, data: { message: '价格表重置繁忙' } })

  const { w } = await mountPage(AISearchConfig, { routePath: '/ai-config' })
  // Trigger a second overlapping loadConfig before firstGet resolves.
  const secondPromise = w.vm.loadConfig()
  secondGet.resolve(ok({
    enabled: true,
    baseUrl: 'https://newer.invalid/v1',
    apiKey: 'KEY_NEW',
    model: 'gpt-new',
    manualModels: ['gpt-new'],
    prompt: 'NEW_PROMPT',
    contextCompressionOrder: ['invalid_strategy'],
    contextCompressionTriggerPercent: 5,
    contextCompressionTargetPercent: 99,
    contextCompressionMaxAttempts: 0,
  }))
  await secondPromise
  await settle()

  // Lenient GET loaded valid baseUrl/model/prompt with safe compression defaults.
  assert.equal(w.vm.configReadFailure, null)
  assert.equal(w.vm.formState.baseUrl, 'https://newer.invalid/v1')
  assert.equal(w.vm.formState.model, 'gpt-new')
  assert.deepEqual(w.vm.formState.contextCompressionOrder, ['server', 'remote', 'local'])
  assert.equal(w.vm.formState.contextCompressionTriggerPercent, 80)
  assert.equal(w.vm.formState.contextCompressionTargetPercent, 50)
  assert.equal(w.vm.formState.contextCompressionMaxAttempts, 3)

  // Stale first GET resolving late MUST NOT overwrite newer state.
  firstGet.resolve(ok({ baseUrl: 'https://stale.invalid/v1', model: 'gpt-stale' }))
  await settle()
  assert.equal(w.vm.formState.baseUrl, 'https://newer.invalid/v1')
  assert.equal(w.vm.formState.model, 'gpt-new')

  // Backend error messages surfaced on save / model price save / delete / reset.
  notices.length = 0
  await w.vm.submitSave('https://newer.invalid/v1')
  assert.ok(notices.some(n => n.level === 'error' && n.text === '上游模型地址格式非法'))

  notices.length = 0
  w.vm.openPriceModal(null)
  w.vm.priceForm.modelName = 'gpt-new'
  w.vm.handleSaveModelPrice()
  await settle()
  assert.ok(notices.some(n => n.level === 'error' && n.text === '该模型价格已存在'))

  notices.length = 0
  await w.vm.handleDeleteModelPrice({ id: 9 })
  assert.ok(notices.some(n => n.level === 'error' && n.text === '默认模型价格不可删除'))

  notices.length = 0
  await w.vm.handleResetModelPrices()
  assert.ok(notices.some(n => n.level === 'error' && n.text === '价格表重置繁忙'))
})

// 2. IpSegment: retire resets busy flags, failed mutation preserves loadFailure, syncFromCache checks ownership
test('IpSegment retire resets busy flags, failed mutation preserves loadFailure without reload, and syncFromCache guards ownership', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let listCalls = 0
  let initialLoad = deferred()
  ipSegApi.getIPSegments = () => {
    listCalls += 1
    if (listCalls === 1) return initialLoad.promise
    return Promise.resolve(ok({
      items: [{ id: 11, startIp: '1.1.1.0', endIp: '1.1.1.255', region: '测试地', asn: '13335' }],
      total: 1,
      summary: { segmentCount: 1, coveredAddresses: 256, asnCount: 1 },
    }))
  }

  const { w } = await mountPage(IpSegment, { routePath: '/ip-segments' })
  assert.equal(w.vm.loading, true)
  // Switch admin mid-request: retire() must reset loading so new admin can load cleanly.
  user.setStoredCurrentUser(ADMIN_B)
  await settle()
  assert.equal(w.vm.busy(), false)
  assert.equal(w.vm.rows.length, 1)

  // Failed mutation must preserve loadFailure and NOT immediately call load() to wipe it.
  const callsBeforeRefresh = listCalls
  ipSegApi.refreshIPSegment = () => Promise.resolve({ status: 502, data: { message: '上游故障' } })
  const refreshOk = await w.vm.refreshRow({ id: 11 })
  await settle()
  assert.equal(refreshOk, false)
  assert.equal(listCalls, callsBeforeRefresh, 'failed mutation must not trigger reload that wipes loadFailure')
  assert.ok(w.vm.loadFailure, 'loadFailure must stay visible after mutation failure')

  // syncFromCache post-await ownership check: switch admin while sync is in flight.
  const syncCall = deferred()
  ipSegApi.syncIPSegmentsFromCache = () => syncCall.promise
  const syncPromise = w.vm.syncFromCache()
  assert.equal(w.vm.syncing, true)
  user.setStoredCurrentUser(ADMIN_A)
  await settle()
  assert.equal(w.vm.syncing, false, 'retire must reset syncing')
  const noticesBefore = notices.length
  const callsBeforeStaleSync = listCalls
  syncCall.resolve(ok({ scanned: 10, inserted: 3 }))
  await syncPromise
  await settle()
  assert.equal(notices.length, noticesBefore, 'stale sync completion must not toast for new admin')
  assert.equal(listCalls, callsBeforeStaleSync, 'stale sync completion must not reload new admin')
})

// 3. Blacklist: retire resets busy flags & refreshPage reloads hits when hits tab active
test('Blacklist retire resets writing/loading flags and refreshPage reloads hits when hits tab is active', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  const pendingDelete = deferred()
  let hitCalls = 0
  blApi.deleteBlacklistEntry = () => pendingDelete.promise
  blApi.getBlacklistEntries = () => Promise.resolve(ok({
    items: [{ id: 1, kind: 'ip', valueMasked: '1.2.3.4', matchMode: 'exact', reason: 'r', enabled: true }],
    total: 1,
  }))
  blApi.getBlacklistHits = () => {
    hitCalls += 1
    return Promise.resolve(ok({ items: [], total: 0 }))
  }

  const { w } = await mountPage(Blacklist, { routePath: '/blacklist' })
  assert.equal(hitCalls, 0, 'entries tab mount should not read hits')

  // Start a delete via reason modal (writing=true) then switch admin: retire() must unlock writing/loading.
  w.vm.confirmDelete({ id: 1, kind: 'ip', valueMasked: '1.2.3.4' })
  w.vm.setDeleteReason('测试删除原因')
  const delPromise = w.vm.submitDelete()
  await settle(2)
  assert.equal(w.vm.writing, true)
  user.setStoredCurrentUser(ADMIN_B)
  await settle()
  assert.equal(w.vm.writing, false)
  assert.equal(w.vm.deleteVisible, false)
  assert.equal(w.vm.loadingEntries, false)
  assert.equal(w.vm.loadingHits, false)
  pendingDelete.resolve(ok({}))
  await delPromise

  // Switch to hits tab and click refreshPage -> must reload hits too.
  w.vm.setActiveTab('hits')
  await settle()
  const before = hitCalls
  w.vm.refreshPage()
  await settle()
  assert.equal(hitCalls, before + 1)
})

// 4. MyDevices: loadExpiry rejection isolation, saveExpiry post-save refresh failure, account switch cleanup, closeRename lock
test('MyDevices isolates loadExpiry rejection, preserves save success on refresh error, clears on account switch, and guards closeRename', async () => {
  user.setStoredCurrentUser(USER_A)
  let currentDevices = [{ id: 1, deviceId: 'dev-a', deviceLabel: 'A-Laptop', status: 'active', renamable: true, removable: true, blockable: true, deletable: false, blocked: false }]
  tikuApi.listMyDevices = () => Promise.resolve(ok({ data: { schemaReady: true, devices: currentDevices } }))
  let expiryReject = true
  tikuApi.getMyDeviceExpiry = () => expiryReject
    ? Promise.reject(new Error('network down'))
    : Promise.resolve(ok({ data: { days: 7, maxDays: 30, allowDisable: true } }))
  axiosHandler = async config => {
    if (config.url === '/api/user/device-limit') {
      return { status: 200, data: { data: { limit: 3, source: 'level', override: -1, levelLimit: 3, upperBound: 3, editable: true, hookReady: true } }, config, headers: {} }
    }
    return { status: 200, data: { schemaReady: true, used: 1, limit: 3, available: 2 }, config, headers: {} }
  }

  const { w } = await mountPage(MyDevices, { routePath: '/my-devices' })
  // Even though loadExpiry rejected, listView and limitView still loaded cleanly!
  assert.equal(w.vm.loading, false)
  assert.equal(w.vm.listView.devices.length, 1)
  assert.equal(w.vm.listView.devices[0].deviceId, 'dev-a')
  assert.equal(w.vm.limitView.loaded, true)
  assert.match(w.vm.failure, /设备过期策略读取失败/)

  // Load expiry cleanly, then test saveExpiry when update succeeds (200) but follow-up loadExpiry rejects.
  expiryReject = false
  await w.vm.reload()
  await settle()
  assert.equal(w.vm.expiryLoaded, true)

  expiryReject = true
  w.vm.expiryDays = 10
  await w.vm.saveExpiry()
  await settle()
  assert.match(w.vm.notice, /设备自动移除时间已更新/, 'must report save succeeded even if refresh failed')
  assert.doesNotMatch(w.vm.failure, /保存设备过期策略失败/, 'must not falsely claim save failed')

  // closeRename must NOT unlock or close while renameSaving is in flight.
  const renameCall = deferred()
  tikuApi.renameMyDevice = () => renameCall.promise
  w.vm.openRename(w.vm.listView.devices[0])
  w.vm.renameDraft = 'Renamed'
  const renamePromise = w.vm.submitRename()
  assert.equal(w.vm.renameSaving, true)
  w.vm.closeRename()
  assert.equal(w.vm.renameOpen, true, 'cannot close modal while saving')
  assert.equal(w.vm.renameSaving, true, 'cannot clear renameSaving while saving')
  renameCall.resolve(ok({}))
  await renamePromise
  await settle()

  // Account switch clears previous user's devices and reloads new user's devices.
  currentDevices = [{ id: 2, deviceId: 'dev-b', deviceLabel: 'B-Desktop', status: 'active', renamable: true, removable: false, blockable: false, deletable: false, blocked: false }]
  expiryReject = false
  user.setStoredCurrentUser(USER_B)
  await settle()
  assert.equal(w.vm.listView.devices.length, 1)
  assert.equal(w.vm.listView.devices[0].deviceId, 'dev-b')
  assert.equal(w.vm.renameTargetId, '')
  assert.equal(w.vm.renameTargetLabel, '')
  assert.equal(w.vm.blockTarget, null)
})

// 5. LocationCache: modal inline error + skipping malformed rows on load
test('LocationCache surfaces manualLookup failure inside modal and skips malformed rows on load', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  tikuApi.getLocationCacheList = () => Promise.resolve(ok({
    configured: true,
    total: 2,
    page: 1,
    pageSize: 20,
    data: [
      { kind: 'ip', lookupKey: '1.1.1.1', source: '', address: 'Valid City' },
      null,
      { kind: 'phone', lookupKey: '13800138000', address: 'Wrong Kind' },
      { kind: 'ip', lookupKey: 12345 },
    ],
  }))
  tikuApi.manualLookupLocationCache = () => Promise.resolve({ status: 400, message: '无效公网 IP' })

  const { w } = await mountPage(LocationCache, { routePath: '/location-cache/ip', meta: { locationKind: 'ip' } })
  // Malformed rows skipped while valid row preserved.
  assert.equal(w.vm.errorMessage, '')
  assert.equal(w.vm.rows.length, 1)
  assert.equal(w.vm.rows[0].lookupKey, '1.1.1.1')

  // Open manual modal and trigger failure -> inline manualError set inside modal & toast emitted.
  await w.vm.openManual()
  await settle()
  w.vm.updateManualKey('127.0.0.1')
  notices.length = 0
  await w.vm.manualLookup()
  await settle()
  assert.equal(w.vm.manualVisible, true)
  assert.match(w.vm.manualError, /127\.0\.0\.1：手动查询失败/)
  const modalAlert = document.querySelector('.ant-modal-body .ant-alert-error')
  assert.ok(modalAlert && modalAlert.textContent.includes('127.0.0.1：手动查询失败'), 'error alert must render inside open manual modal')
  assert.ok(notices.some(n => n.level === 'error' && n.text.includes('127.0.0.1：手动查询失败')))
})

// 6. LogList: account switch closes drawer, fetchOriginal failure reverts revealed state & toasts, blur dedup
test('LogList closes detail drawer on account switch, reverts revealedFields on fetchOriginal failure, and deduplicates filter blur', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let logCalls = 0
  tikuApi.getLogList = () => {
    logCalls += 1
    return Promise.resolve(ok({
      data: [{ id: 501, module: 'search', action: 'search', status: 'success', summary: '***', detail: '***', sensitiveHit: true, serverMasked: true }],
      total: 1,
      page: 1,
      pageSize: 10,
    }))
  }
  tikuApi.getLogSensitiveOriginal = () => Promise.resolve({ status: 500, message: '原文服务暂不可用' })

  const { w } = await mountPage(LogList, { routePath: '/logs' })
  assert.equal(logCalls, 1)

  // Blur dedup: untouched blur fires 0 extra GETs.
  w.vm.onTextFilterBlur('requestId')
  w.vm.onTextFilterBlur('clientIp')
  await settle()
  assert.equal(logCalls, 1)

  // Enter then blur fires only 1 GET.
  w.vm.filters.requestId = 'req-123'
  w.vm.onFilterChange()
  w.vm.onTextFilterBlur('requestId')
  await settle()
  assert.equal(logCalls, 2)

  // Changed value on blur fires 1 GET.
  w.vm.filters.clientIp = '8.8.8.8'
  w.vm.onTextFilterBlur('clientIp')
  await settle()
  assert.equal(logCalls, 3)

  // fetchOriginal failure reverts revealedFields and emits error toast.
  notices.length = 0
  w.vm.setRevealed(501, 'summary', true)
  await settle()
  assert.equal(w.vm.isRevealed(501, 'summary'), false, 'failed reveal must not stay true with blank/masked content')
  assert.ok(notices.some(n => n.level === 'error' && n.text.includes('原文服务暂不可用')))

  // Open detail drawer then switch account -> drawer closes cleanly.
  w.vm.openLogDetail(w.vm.dataSource[0])
  assert.equal(w.vm.logDetailOpen, true)
  user.setStoredCurrentUser(ADMIN_B)
  await settle()
  assert.equal(w.vm.logDetailOpen, false)
  assert.equal(w.vm.selectedLogRecord, null)
})

// 7. BillingRecordList: blur dedup on requestId, provider, clientIp
test('BillingRecordList deduplicates untouched blur and Enter+blur on requestId, provider, and clientIp', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let billingCalls = 0
  tikuApi.getBillingRecords = () => {
    billingCalls += 1
    return Promise.resolve(ok({ data: [], total: 0, page: 1, pageSize: 10, summary: { currentPageAmount: 0, totalAmount: 0 } }))
  }

  const { w } = await mountPage(BillingRecordList, { routePath: '/billing', meta: { viewMode: 'admin' } })
  assert.equal(billingCalls, 1)

  // Untouched blurs do not re-fetch.
  w.vm.onTextFilterBlur('requestId')
  w.vm.onTextFilterBlur('provider')
  w.vm.onTextFilterBlur('clientIp')
  await settle()
  assert.equal(billingCalls, 1)

  // Enter followed by blur fires only once.
  w.vm.filters.provider = 'ai'
  w.vm.onFilterChange()
  w.vm.onTextFilterBlur('provider')
  await settle()
  assert.equal(billingCalls, 2)

  // Changed value followed by blur fires once.
  w.vm.filters.requestId = 'req-99'
  w.vm.onTextFilterBlur('requestId')
  await settle()
  assert.equal(billingCalls, 3)
  w.vm.onTextFilterBlur('requestId')
  await settle()
  assert.equal(billingCalls, 3)
})

// 8. AgreementAdmin & AgreementSupport
test('AgreementAdmin tolerates empty/null exam_client nextCursor, recovers broken contacts, accepts normalized email, and opens legacy draft versions', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let cursorValue = ''
  agreementApi.listAgreementRecords = (scope) => {
    if (scope === 'exam_client') {
      return Promise.resolve(ok({
        items: [{ scriptId: 101, state: 'available', version: 'v1.0', acceptedAt: '2026-11-01T00:00:00Z' }],
        nextCursor: cursorValue,
      }))
    }
    return Promise.resolve(ok([]))
  }
  agreementApi.listAgreementDrafts = () => Promise.resolve(ok([
    { id: 7, scope: 'exam_client', version: 'LEGACY_V1', summary: 'old summary', revision: 1 },
  ]))
  agreementApi.getAgreementDraft = () => Promise.resolve(ok({
    type: 'user_agreement',
    audience: 'all_devices',
    draft: { id: 7, scope: 'exam_client', version: 'LEGACY_V1', summary: 'old summary', body: 'old body', revision: 1 },
  }))
  agreementApi.getAgreementContacts = () => Promise.resolve({ status: 500, data: {} })
  agreementApi.putAgreementContacts = () => Promise.resolve(ok({
    channels: [{ kind: 'email', value: 'support@example.com' }],
  }))

  const { w } = await mountPage(AgreementAdmin, { routePath: '/agreements' })
  // Switch to exam_client -> empty string nextCursor succeeds with hasNext=false.
  await w.get('[data-agreement-scope="exam_client"]').trigger('click')
  await settle()
  assert.doesNotMatch(w.text(), /同意记录读取失败/)
  assert.equal(w.find('[data-action="next-records"]').exists(), false)

  // Null nextCursor also succeeds cleanly.
  cursorValue = null
  await w.get('[data-action="refresh-records"]').trigger('click')
  await settle()
  assert.doesNotMatch(w.text(), /同意记录读取失败/)

  // Legacy draft version can still be opened in edit mode.
  await w.get('[data-action="edit"]').trigger('click')
  await settle()
  assert.equal(document.querySelector('#agreement-version')?.value, 'LEGACY_V1')
  document.querySelector('[data-action="cancel"]')?.click()
  await settle()

  // Broken contacts read shows recovery button; clicking it unlocks form; uppercase email confirmed against lowercase backend response.
  await w.get('[data-action="edit-contacts"]').trigger('click')
  await settle()
  const resetBtn = w.get('[data-action="reset-contacts"]')
  await resetBtn.trigger('click')
  await settle()
  const emailInput = w.get('#agreement-contact-email')
  await emailInput.setValue('Support@Example.COM')
  await w.get('form.contact-form').trigger('submit')
  await settle()
  assert.match(w.text(), /公开联系方式已保存/)
  assert.equal(emailInput.element.value, 'support@example.com')
})

test('AgreementSupport aborts stalled fetch after 15s timeout and shows retryable error state', async () => {
  const timeouts = []
  const origSetTimeout = globalThis.setTimeout
  const origClearTimeout = globalThis.clearTimeout
  globalThis.setTimeout = (fn, delay, ...args) => {
    if (delay === 15_000) {
      const id = { cancelled: false, fn }
      timeouts.push(id)
      return id
    }
    return origSetTimeout(fn, delay, ...args)
  }
  globalThis.clearTimeout = id => {
    if (id && typeof id === 'object' && 'cancelled' in id) {
      id.cancelled = true
      return
    }
    return origClearTimeout(id)
  }
  try {
    globalThis.fetch = (_url, options) => new Promise((_resolve, reject) => {
      options.signal.addEventListener('abort', () => reject(Object.assign(new Error('Aborted'), { name: 'AbortError' })), { once: true })
    })
    const { w } = await mountPage(AgreementSupport, { routePath: '/agreement-support' })
    assert.ok(timeouts.length >= 2, 'should schedule 15s timeouts for contacts and release fetches')
    // Fire all 15s timeout callbacks.
    for (const t of timeouts) {
      if (!t.cancelled) t.fn()
    }
    await settle()
    assert.ok(w.find('[data-agreement-support-retry="contacts"]').exists())
    assert.ok(w.find('[data-agreement-support-retry="release"]').exists())
  } finally {
    globalThis.setTimeout = origSetTimeout
    globalThis.clearTimeout = origClearTimeout
  }
})

// 9. AdminServiceStatus: metrics panel visible on error for admin, hidden for non-admin, omitted zero fields accepted
test('AdminServiceStatus renders SystemMetricsPanel on status error for admin only and tolerates omitted zero breakdown/point fields', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  statusApi.getAdminServiceStatus = () => Promise.resolve({ status: 500, data: {} })
  const { w } = await mountPage(AdminServiceStatus, { routePath: '/admin/service-status' })
  assert.equal(w.find('.system-metrics-panel').exists(), true, 'metrics panel stays visible on API failure')

  // Omitted zero fields in breakdown & points are accepted cleanly.
  statusApi.getAdminServiceStatus = () => Promise.resolve(ok({
    schemaVersion: 1,
    summary: { status: 'healthy', windowMinutes: 60, totalRequests: 5, successRequests: 5, failedRequests: 0, avgLatencyMs: 12, breakdown: {} },
    points: [{ minute: 1000, totalRequests: 5, successRequests: 5 }],
  }))
  await w.vm.load()
  await settle()
  assert.equal(w.vm.errorMessage, '')
  assert.equal(w.vm.payload.summary.breakdown.upstream, 0)
  assert.equal(w.vm.payload.points[0].timeoutFailures, 0)

  // Non-admin must not see SystemMetricsPanel.
  user.setStoredCurrentUser(USER_A)
  await settle()
  assert.equal(w.find('.system-metrics-panel').exists(), false)
})

// 10. ArchivedUsers, BindingHistory, DeviceAdmin, ExtensionLogs, Profile, RechargeOrderList quick checks
test('ArchivedUsers gates AdminDataTransfer by canManage and checks ownership after restore await', async () => {
  user.setStoredCurrentUser(USER_A)
  const { w: nonAdmin } = await mountPage(ArchivedUsers, { routePath: '/archived-users' })
  assert.equal(nonAdmin.find('.stub-data-transfer').exists(), false)
  nonAdmin.unmount()

  user.setStoredCurrentUser(ADMIN_A)
  const restoreCall = deferred()
  archivedApi.restoreArchivedUser = () => restoreCall.promise
  const { w } = await mountPage(ArchivedUsers, { routePath: '/archived-users' })
  assert.equal(w.find('.stub-data-transfer').exists(), true)
  const restorePromise = w.vm.startRestore({ id: 42, username: 'old_user' })
  assert.equal(w.vm.restoring, true)
  user.setStoredCurrentUser(ADMIN_B)
  await settle()
  assert.equal(w.vm.restoring, false)
  assert.equal(w.vm.loading, false)
  const noticesBefore = notices.length
  restoreCall.resolve(ok({}))
  await restorePromise
  assert.equal(notices.length, noticesBefore, 'stale restore completion must not toast for new admin')
})

test('BindingHistory uses reactive columns and reloads on account switch', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let bindingCalls = 0
  bindingApi.getBindingHistory = () => {
    bindingCalls += 1
    return Promise.resolve(ok({ items: [{ id: bindingCalls, userId: 1, state: 'active', valueMasked: '138****' }], total: 1 }))
  }
  const { w } = await mountPage(BindingHistory, { routePath: '/binding-history', routeName: 'binding-history' })
  assert.equal(w.vm.columns[2].title, '微信')
  assert.equal(bindingCalls, 1)
  user.setStoredCurrentUser(ADMIN_B)
  await settle()
  assert.equal(bindingCalls, 2)
  assert.equal(w.vm.rows[0].id, 2)
})

test('DeviceAdmin does not reload rows after failed unbind', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let listCalls = 0
  deviceAdminApi.getAdminDevices = () => {
    listCalls += 1
    return Promise.resolve(ok({ items: [], total: 0, revocationSupported: true }))
  }
  deviceAdminApi.unbindAdminDevice = () => Promise.resolve({ status: 500, data: { message: 'boom' } })
  const { w } = await mountPage(DeviceAdmin, { routePath: '/device-admin' })
  const before = listCalls
  const okRes = await w.vm.confirmUnbind({ id: 9, deviceId: 'dev-1', active: true, unbindable: true })
  assert.equal(okRes, false)
  assert.equal(listCalls, before)
})

test('ExtensionLogs accepts 0-byte log text, prioritizes max_size/max_unit case-insensitively, and allows policy recovery on read failure', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  extLogApi.listClientRunLogs = () => Promise.resolve(ok({
    entries: [{ id: 1, user_id: 1, username: 'u', device_id: 'd', mode: 'extension', launch_id: '11111111-1111-1111-1111-111111111111', version: '1.0', lines: 0, bytes: 0, received_at: '2026-11-01T00:00:00Z', started_at: '2026-11-01T00:00:00Z' }],
  }))
  extLogApi.getClientRunLog = () => Promise.resolve(ok({ id: 1, text: '' }))
  extLogApi.getExtensionLogPolicy = () => Promise.resolve({ status: 500, data: {} })

  const { w } = await mountPage(ExtensionLogs, { routePath: '/extension-logs' })
  // 0-byte run log loaded cleanly without detail error!
  assert.doesNotMatch(w.text(), /完整客户端日志读取失败/)
  assert.ok(w.find('[data-run-log-text]').exists())

  // Policy recovery unlocks form on read failure.
  await w.get('[data-action="recover-default-policy"]').trigger('click')
  await settle()
  assert.ok(w.find('#extension-log-retention').exists())

  // max_size/max_unit prioritized over max_gb with case-insensitive unit.
  extLogApi.getExtensionLogPolicy = () => Promise.resolve(ok({ enabled: true, retention_days: 14, max_gb: 99, max_size: 250, max_unit: 'mb' }))
  const { w: w2 } = await mountPage(ExtensionLogs, { routePath: '/extension-logs-2' })
  assert.equal(w2.get('#extension-log-size').element.value, '250')
  assert.equal(w2.get('#extension-log-unit').element.value, 'MB')
})

test('Profile maps banned/closing status, confirms cleared null nickname, and accepts omitted booleans in public settings', async () => {
  user.setStoredCurrentUser(USER_A)
  tikuApi.getCurrentUser = () => Promise.resolve(ok({ ...USER_A, status: 'banned' }))
  tikuApi.getPublicRegisterStatus = () => Promise.resolve(ok({ captchaProvider: 'local' }))
  tikuApi.updateCurrentUserProfile = ({ username }) => Promise.resolve(ok({ ...USER_A, status: 'closing', username, nickname: null }))

  const { w } = await mountPage(Profile, { routePath: '/profile' })
  assert.equal(w.vm.statusText('banned'), '已封禁')
  assert.equal(w.vm.statusText('closing'), '注销中')
  assert.equal(w.vm.statusText('disabled'), '已禁用')
  assert.equal(w.vm.bindingSettingsKnown.phone, true)
  assert.equal(w.vm.bindingSettingsKnown.wechat, true)

  // Cleared nickname confirmed when server returns null.
  w.vm.profileForm.username = 'cleaned_user'
  w.vm.profileForm.nickname = '   '
  await w.findAll('form')[0].trigger('submit')
  await settle()
  assert.equal(w.vm.currentUser.username, 'cleaned_user')
  assert.equal(w.vm.statusText('closing'), '注销中')
})

test('RechargeOrderList deduplicates Enter+blur on paymentProvider and locks/cancels status modal safely', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let orderCalls = 0
  tikuApi.getRechargeOrders = () => {
    orderCalls += 1
    return Promise.resolve(ok({
      data: [{ id: 1, orderNo: 'ORD-1', status: 'pending', amount: 10, userId: USER_A.id, username: USER_A.username }],
      total: 1,
      page: 1,
      pageSize: 10,
      summary: { totalAmount: 10, currentPageAmount: 10 },
    }))
  }
  const statusSave = deferred()
  tikuApi.updateRechargeOrderStatus = () => statusSave.promise

  const { w } = await mountPage(RechargeOrderList, { routePath: '/recharge-orders' })
  assert.equal(orderCalls, 1)

  // Enter then blur on paymentProvider fires only 1 GET.
  w.vm.renderHandlers.setProvider('epay')
  w.vm.renderHandlers.onProviderEnter()
  w.vm.renderHandlers.onProviderBlur()
  await settle()
  assert.equal(orderCalls, 2)

  // Status modal cancel bumps request token; while submitting, cancel is locked.
  w.vm.renderHandlers.openStatusModal(w.vm.dataSource[0])
  w.vm.statusTarget.next = 'awaiting_callback'
  const submitPromise = w.vm.renderHandlers.submitStatusChange()
  assert.equal(w.vm.statusSubmitting, true)
  w.vm.renderHandlers.cancelStatusModal()
  assert.equal(w.vm.statusModalVisible, true, 'cannot close while submitting')
  // Force dismiss via modal open=false -> watcher bumps statusRequest so late response is ignored.
  w.vm.statusModalVisible = false
  await settle(2)
  const callsBeforeLate = orderCalls
  statusSave.resolve(ok({ message: 'late' }))
  await submitPromise
  await settle()
  assert.equal(orderCalls, callsBeforeLate, 'late status response after dismissal must not reload')
})

// 11. AccessTokenManagement: finite numeric strings accepted in loadTokenSummary
test('AccessTokenManagement accepts finite non-negative numeric strings in loadTokenSummary while rejecting invalid values', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  tikuApi.getAccessTokensSummary = () => Promise.resolve(ok({
    total: '5',
    enabledCount: '3',
    disabledCount: '2',
    totalAmountUsed: '12.345',
  }))
  const { w } = await mountPage(AccessTokenManagement, { routePath: '/tokens', meta: { viewMode: 'admin' } })
  assert.equal(w.vm.summaryError, false)
  assert.equal(w.vm.summary.total, 5)
  assert.equal(w.vm.summary.enabledCount, 3)
  assert.equal(w.vm.summary.disabledCount, 2)
  assert.equal(w.vm.summary.totalAmountUsed, 12.345)

  // Negative or blank strings still rejected cleanly.
  tikuApi.getAccessTokensSummary = () => Promise.resolve(ok({ total: '-1', enabledCount: '0', disabledCount: '0', totalAmountUsed: '' }))
  await w.vm.loadTokenSummary()
  await settle()
  assert.equal(w.vm.summaryError, true)
})

// 12. ExtensionUpdates + ExtensionTestPanel: retry button on read failure + test panel recovery controls
test('ExtensionUpdates offers retryable alert on load failure and ExtensionTestPanel offers recovery delete/upload without toggle/sha256', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let configAttempts = 0
  extUpdateApi.getExtensionUpdateConfig = () => {
    configAttempts += 1
    return configAttempts === 1
      ? Promise.resolve({ status: 502, data: {} })
      : Promise.resolve(ok({ config: { autoUpdate: false, intervalMinutes: 60, edgeId: '', chromeId: '' }, sources: [] }))
  }
  let deleteCalls = 0
  extUpdateApi.getExtensionTest = () => Promise.resolve({ status: 500, data: {} })
  extUpdateApi.deleteExtensionTest = () => {
    deleteCalls += 1
    return Promise.resolve(ok({ enabled: false, release: null }))
  }

  const { w } = await mountPage(ExtensionUpdates, { routePath: '/extension-updates' })
  // Retry button appears on initial GET failure and recovers.
  const retryConfig = w.get('[data-action="retry-extension-config"]')
  await retryConfig.trigger('click')
  await settle()
  assert.equal(configAttempts, 2)

  // Open ExtensionTestPanel -> GET fails -> shows recovery block (no toggle/sha256!) and delete recovery succeeds.
  await w.get('[data-test-read]').trigger('click')
  await settle()
  assert.equal(w.find('[data-test-toggle]').exists(), false)
  assert.equal(w.find('[data-test-sha256]').exists(), false)
  assert.ok(w.find('[data-test-recovery]').exists())
  assert.ok(w.find('[data-test-upload]').exists())
  await w.get('[data-test-recovery-delete]').trigger('click')
  const findConfirm = () => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === '确认删除')
  for (let i = 0; i < 30 && !findConfirm(); i += 1) await new Promise(resolve => setTimeout(resolve, 10))
  const confirmBtn = findConfirm()
  assert.ok(confirmBtn)
  confirmBtn.click()
  await settle()
  assert.equal(deleteCalls, 1)
})

// 13. IntelligentImport: normalizePaper tolerates null optional fields & handleChange surfaces 401/403 cleanly
test('IntelligentImport tolerates JSON null optional fields in normalizePaper and reports 401/403 upload failures clearly', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  const { w } = await mountPage(IntelligentImport, { routePath: '/intelligent-import' })

  // 401 upload error surfaces session expired message (before loading unsaved draft).
  const uploadFile = { uid: 'u-401', name: 'sample.docx', size: 128 }
  const accepted = w.vm.beforeUpload(uploadFile)
  assert.equal(accepted, true)
  w.vm.handleChange({ file: { ...uploadFile, status: 'error', error: { status: 401 } } })
  await settle()
  assert.match(w.vm.importError, /登录状态已失效/)

  // normalizePaper tolerates JSON null for optional fields.
  w.vm.processPaperData([
    { content: '1+1=?', typeAlias: null, hintMsg: null, course_name: null, source_name: null, extra: null, options: null, answer: ['2'] },
    { content: '选A', typeAlias: '单选题', options: [{ name: null, value: '选项一' }], answer: null },
  ])
  await settle()
  assert.equal(w.vm.data.length, 2)
  assert.equal(w.vm.data[0].content, '1+1=?')
  assert.equal(w.vm.data[0].typeAlias, undefined)
  assert.equal(w.vm.data[1].options[0].value, '选项一')
  assert.equal(w.vm.data[1].answer, undefined)
})

// 14. Login: /login shows retryable warning when public settings fail; /admin-login accepts case-insensitive ADMIN role
test('Login shows retryable warning on /login when getPublicRegisterStatus fails and accepts uppercase ADMIN role on admin-login', async () => {
  tikuApi.getPublicRegisterStatus = () => Promise.resolve({ status: 503, data: {} })
  const { w: userLogin } = await mountPage(Login, { routePath: '/login', routeName: 'login' })
  assert.equal(userLogin.vm.publicSettingsFailed, true)
  assert.ok(userLogin.find('[data-action="retry-public-settings"]').exists())
  userLogin.unmount()

  // Admin login accepts uppercase role: 'ADMIN' via isAdminUser().
  tikuApi.getAdminLoginSettings = () => Promise.resolve(ok({ siteName: '题库', captchaProvider: 'local' }))
  tikuApi.adminLogin = () => Promise.resolve(ok({}))
  tikuApi.checkUserSession = () => Promise.resolve(ok({ id: 9001, username: 'upper_admin', role: 'ADMIN', status: 'enabled' }))
  const { w: adminLogin, router } = await mountPage(Login, {
    routePath: '/admin-login',
    routeName: 'admin-login',
    extraRoutes: [{ path: '/blacklist', component: { template: '<div />' } }],
  })
  adminLogin.vm.loginForm.username = 'upper_admin'
  adminLogin.vm.loginForm.password = 'secret123'
  await adminLogin.vm.handleLogin()
  await settle()
  assert.equal(router.currentRoute.value.path, '/blacklist')
})

// 15. OCRCache: RequestFailureAlert retryable + addOCRCache surfaces backend message while keeping prefix
test('OCRCache exposes retryable RequestFailureAlert and surfaces backend error detail in addOCRCache', async () => {
  user.setStoredCurrentUser(ADMIN_A)
  let listCalls = 0
  tikuApi.getAIOCRCacheEntries = () => {
    listCalls += 1
    return listCalls === 1
      ? Promise.resolve({ status: 503, data: {} })
      : Promise.resolve(ok({ data: [], total: 0, page: 1, pageSize: 20, configured: true }))
  }
  tikuApi.testAIToolCall = () => Promise.resolve({ status: 200, data: { success: false, message: '图片下载超时' } })

  const { w } = await mountPage(OCRCache, { routePath: '/ocr-cache', stubs: { OCRBatchRecognition: { template: '<span />' } } })
  const retryBtn = w.find('[data-action="retry-request"]')
  assert.ok(retryBtn.exists(), 'OCRCache RequestFailureAlert should render retry button')
  await retryBtn.trigger('click')
  await settle()
  assert.equal(listCalls, 2)

  w.vm.openAddDialog()
  await settle()
  w.vm.setAddURL('https://example.com/test.png')
  await w.vm.addOCRCache()
  await settle()
  assert.match(w.vm.addError, /图片识别未成功/)
  assert.match(w.vm.addError, /图片下载超时/)
})

