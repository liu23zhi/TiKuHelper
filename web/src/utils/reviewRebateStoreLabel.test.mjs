import test from 'node:test'
import assert from 'node:assert/strict'
import { REVIEW_REBATE_STORE_LABELS, reviewRebateStoreLabel } from './reviewRebateStoreLabel.js'

// 商店展示口径（TODO.md §16.1）。
//
// 为什么钉死全名：裸 `edge` / `chrome` 在界面上是一句用户看不懂的代号，
// 而这一栏的唯一作用是告诉用户「去哪儿评价」。只显示 URL 更糟 ——
// 用户在移动端看不到链接文字，等于没有入口。
test('商店代号展示为商店全名', () => {
  assert.equal(reviewRebateStoreLabel('edge'), 'Microsoft Edge 扩展商店')
  assert.equal(reviewRebateStoreLabel('chrome'), 'Chrome 网上应用店')
})

// 未知代号不能兜底成空串：空串会让整行看起来像「商店未配置」，
// 而实际是「前端拿到了没见过的 source」，两者的处置完全不同。
test('未知商店代号返回占位符而不是空串', () => {
  assert.equal(reviewRebateStoreLabel('firefox'), '—')
  assert.equal(reviewRebateStoreLabel(''), '—')
  assert.equal(reviewRebateStoreLabel(undefined), '—')
  assert.equal(reviewRebateStoreLabel(null), '—')
})

// 常量表与取值函数必须是同一份事实：两处各写一遍，改一处就会漂移。
test('常量表与取值函数保持一致', () => {
  for (const [source, label] of Object.entries(REVIEW_REBATE_STORE_LABELS)) {
    assert.equal(reviewRebateStoreLabel(source), label)
  }
})
