// Anonymous browser and signed-in account receipts both belong to WebUI.
// A client type filter can narrow a scope but never selects the agreement.
export const agreementScopes = [
  { value: 'webui', label: 'WebUI', kinds: ['web_account', 'web_browser'] },
  { value: 'extension', label: '浏览器扩展', kinds: ['extension'] },
  { value: 'native_browser', label: 'EXE 多浏览器模式', kinds: ['native_browser'] },
  { value: 'exam_client', label: 'EXE 考试模式', kinds: ['exam_client'] },
]

export const adminAgreementScopes = [...agreementScopes, { value: 'legacy', label: '历史通用协议（只读）' }]
export const clientKinds = new Map([
  ['web_account', 'WebUI（登录账号）'], ['web_browser', 'WebUI（匿名浏览器）'],
  ['extension', '浏览器扩展'], ['native_browser', 'EXE 多浏览器模式'], ['exam_client', 'EXE 考试模式'],
  ['unknown', '未知'],
])
