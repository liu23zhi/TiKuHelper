import { defineAsyncComponent, h } from 'vue'
import { message } from 'ant-design-vue'

const CHUNK_TOAST_KEY = 'route-load-failure'
const CHUNK_ERROR_RE = /Loading (?:CSS )?chunk|Failed to fetch dynamically imported module|Importing a module script failed/i

export function isChunkLoadError(error) {
  return error?.name === 'ChunkLoadError' || CHUNK_ERROR_RE.test(String(error?.message || ''))
}

export function showChunkLoadErrorToast() {
  if (typeof message?.error !== 'function') return
  message.error({
    key: CHUNK_TOAST_KEY,
    duration: 0,
    content: h('span', { style: { display: 'inline-flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' } }, [
      '页面资源加载失败。刷新会丢弃未保存内容，请确认后重试。',
      h('button', {
        type: 'button',
        'aria-label': '刷新页面',
        style: { minHeight: '44px', padding: '0 12px', cursor: 'pointer' },
        onClick: () => window.location.reload(),
      }, '刷新页面'),
      h('button', {
        type: 'button',
        'aria-label': '关闭提示',
        style: { minHeight: '44px', padding: '0 12px', cursor: 'pointer' },
        onClick: () => message.destroy(CHUNK_TOAST_KEY),
      }, '关闭'),
    ]),
  })
}

export function defineResilientAsyncComponent(loader, options = {}) {
  const {
    timeout = 20_000,
    errorMessage = '页面组件加载失败，资源可能已更新，请刷新页面重试。',
    errorComponent,
    onError,
    ...rest
  } = options

  const defaultErrorComponent = () => h('div', {
    role: 'alert',
    style: {
      display: 'flex',
      flexDirection: 'column',
      alignItems: 'center',
      justifyContent: 'center',
      gap: '12px',
      padding: '24px',
      textAlign: 'center',
    },
  }, [
    h('p', { style: { margin: 0 } }, errorMessage),
    h('button', {
      type: 'button',
      'aria-label': '刷新页面',
      style: { minHeight: '44px', padding: '0 16px', cursor: 'pointer' },
      onClick: () => window.location.reload(),
    }, '刷新页面'),
  ])

  return defineAsyncComponent({
    loader,
    timeout,
    errorComponent: errorComponent || defaultErrorComponent,
    onError(error, retry, fail, attempts) {
      if (isChunkLoadError(error)) showChunkLoadErrorToast()
      if (typeof onError === 'function') {
        onError(error, retry, fail, attempts)
      } else {
        fail()
      }
    },
    ...rest,
  })
}
