// 评价返现的商店展示口径（TODO.md §16.1）。
//
// 为什么要有这一份常量表，而不是在页面里就地写三元表达式：
// 商店全名同时出现在「商店」描述项、「前往 …」按钮和商店切换器三处，
// 三处各写一份必然漂移，而漂移的症状是「同一个商店在两个位置叫两个名字」。
export const REVIEW_REBATE_STORE_LABELS = Object.freeze({
  edge: 'Microsoft Edge 扩展商店',
  chrome: 'Chrome 网上应用店',
})

// reviewRebateStoreLabel 把 source 代号转成商店全名。
//
// 未知代号返回 `—`（与列表里其它「无值」占位一致），**不返回空串**：
// 空串在界面上等价于「这一栏没有内容」，会把「前端拿到了没见过的 source」
// 伪装成「商店未配置」，两者的排查方向完全不同。
export function reviewRebateStoreLabel(source) {
  const key = String(source ?? '').trim().toLowerCase()
  return REVIEW_REBATE_STORE_LABELS[key] ?? '—'
}
