import { nextTick, watch } from 'vue'

// 切换方式后表单会按 key 重建。仅当原单选项被移除且焦点落回 body 时接续键盘导航。
export function useAuthModeFocus(root, key) {
  watch(key, () => {
    const owner = root.value
    const previous = owner?.querySelector('input[type="radio"][name]:focus')
    if (!previous) return
    nextTick(() => {
      if (root.value !== owner || previous.isConnected || document.activeElement !== document.body) return
      const checked = owner.querySelectorAll('input[type="radio"]:checked')
      Array.from(checked).find(input => input.name === previous.name)?.focus({ preventScroll: true })
    })
  })
}
