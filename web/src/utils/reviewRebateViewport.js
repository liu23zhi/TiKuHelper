// 窄屏/宽屏切换的判据（TODO.md §16.4 第三项）。
//
// 为什么单独抽一个 util 而不是就地写 `window.matchMedia(...).matches`：
//  1. 断点在多处使用（提交列表操作列、将来其它表格）时必须同源；
//  2. 纯函数才能在 node 测试里断言边界（767 / 768），不必挂载组件。
//
// 768 是 ant-design-vue 的 md 断点：`< 768` 视为窄屏。
export const REVIEW_REBATE_NARROW_MAX_WIDTH = 767

// reviewRebateIsNarrowViewport 判断当前视口是否窄屏。
//
// 参数缺省时读 window；显式传 width 便于测试。
export function reviewRebateIsNarrowViewport(width) {
  const value = Number(width ?? (typeof window !== 'undefined' ? window.innerWidth : 0))
  if (!Number.isFinite(value) || value <= 0) return false
  return value <= REVIEW_REBATE_NARROW_MAX_WIDTH
}

// reviewRebateNarrowQuery 是配套的媒体查询串，供 useCompactActions 在
// 视口变化时收到通知（而不是只在挂载时读一次）。
export const REVIEW_REBATE_NARROW_QUERY = `(max-width: ${REVIEW_REBATE_NARROW_MAX_WIDTH}px)`