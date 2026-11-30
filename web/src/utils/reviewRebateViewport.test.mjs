import test from 'node:test'
import assert from 'node:assert/strict'
import {
  REVIEW_REBATE_NARROW_MAX_WIDTH,
  REVIEW_REBATE_NARROW_QUERY,
  reviewRebateIsNarrowViewport,
} from './reviewRebateViewport.js'

// 边界必须是 767/768 两侧各一条：只测 375 的话，把边界写成 999 也能过。
test('窄屏判定在 767 与 768 两侧分离', () => {
  assert.equal(REVIEW_REBATE_NARROW_MAX_WIDTH, 767)
  assert.equal(reviewRebateIsNarrowViewport(375), true)
  assert.equal(reviewRebateIsNarrowViewport(767), true)
  assert.equal(reviewRebateIsNarrowViewport(768), false)
  assert.equal(reviewRebateIsNarrowViewport(1440), false)
})

test('非法宽度按宽屏处理', () => {
  // 读不到视口时不应该把界面切成「更多」菜单：宽屏布局是信息更完整的那个，
  // 猜错方向的代价更小。
  assert.equal(reviewRebateIsNarrowViewport(undefined ?? 0), false)
  assert.equal(reviewRebateIsNarrowViewport(0), false)
  assert.equal(reviewRebateIsNarrowViewport(-1), false)
  assert.equal(reviewRebateIsNarrowViewport('abc'), false)
})

test('媒体查询串与断点常量同源', () => {
  assert.equal(REVIEW_REBATE_NARROW_QUERY, '(max-width: 767px)')
})