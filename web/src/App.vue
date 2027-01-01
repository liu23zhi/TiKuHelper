<template>
  <div id="app">
    <a-config-provider :locale="locale" :theme="antdTheme" :auto-insert-space-in-button="false">
      <WebAgreementGate v-if="$route?.meta?.webAgreement" :route-scope="$route.meta.webAgreement">
        <router-view />
      </WebAgreementGate>
      <router-view v-else />
    </a-config-provider>
  </div>
</template>

<script>
import { computed, h, onBeforeUnmount, onMounted, provide, ref } from 'vue'
import { ConfigProvider, theme } from 'ant-design-vue'
import { antTokens } from './styles/antTheme.mjs'
import zhCN from 'ant-design-vue/lib/locale/zh_CN'
import { createThemeController, THEME_CONTROLLER_KEY } from './utils/themeMode.mjs'
import { getPublicRegisterStatus, getAdminLoginSettings } from './api/TikuComponentApi'
import { getStoredCurrentUser } from './utils/currentUser'
import { applySiteName } from './utils/siteName'
import { installLegacyFormFallback } from './utils/legacyFormAccessibility.mjs'
import { defineResilientAsyncComponent } from './utils/chunkLoadRecovery'

// Login and public support need no gate. The protected router view is a slot
// of the gate, so a slow or failed download cannot expose the page.
const WebAgreementGate = defineResilientAsyncComponent(
  () => import(/* webpackChunkName: "web-agreement" */ './components/WebAgreementGate.vue'),
  {
    loadingComponent: () => h('p', { role: 'status' }, '正在加载用户协议…'),
    errorComponent: () => h('div', {
      style: {
        minHeight: '100vh',
        display: 'grid',
        placeItems: 'center',
        padding: '1rem',
        background: 'var(--bg)',
      },
    }, [
      h('section', {
        role: 'alert',
        style: {
          maxWidth: '28rem',
          width: '100%',
          padding: '1.5rem',
          background: 'var(--surface)',
          color: 'var(--text)',
          border: '1px solid var(--border)',
          borderRadius: 'var(--radius-card, 12px)',
          boxShadow: 'var(--shadow-2)',
          textAlign: 'center',
        },
      }, [
        h('p', { style: { margin: '0 0 1rem' } }, '用户协议加载失败，资源可能已更新，请刷新页面重试。'),
        h('button', {
          type: 'button',
          'aria-label': '刷新页面',
          style: {
            minHeight: '44px',
            padding: '0.45rem 1rem',
            border: '1px solid transparent',
            borderRadius: 'var(--radius-control, 6px)',
            background: 'var(--primary)',
            color: 'var(--on-primary)',
            cursor: 'pointer',
          },
          onClick: () => window.location.reload(),
        }, '刷新页面'),
      ]),
    ]),
  },
)

export default {
  name: 'App',
  components: { AConfigProvider: ConfigProvider, WebAgreementGate },
  setup() {
    let stopLegacyForms = () => {}
    const controller = createThemeController()
    provide(THEME_CONTROLLER_KEY, controller)
    const themeState = ref(controller.getState())
    const stopTheme = controller.subscribe(state => { themeState.value = state })
    const antdTheme = computed(() => {
      const dark = themeState.value.resolved === 'dark'
      return {
        algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm,
        token: antTokens(typeof document === 'undefined' ? null : document.documentElement),
      }
    })
    onBeforeUnmount(() => { stopLegacyForms(); stopTheme(); controller.dispose() })
    onMounted(() => {
      if (typeof document !== 'undefined') stopLegacyForms = installLegacyFormFallback(document.body)
      // Login pages load their own challenge metadata, including the site name.
      if (/^\/(?:admin-login|login)\/?$/i.test(window.location.pathname)) return
      const settings = getStoredCurrentUser()?.adminEntry ? getAdminLoginSettings() : getPublicRegisterStatus()
      settings.then((res) => {
        if (res?.status === 200) {
          applySiteName(res?.data?.siteName)
        }
      }).catch(() => {
        applySiteName()
      })
    })
    return { locale: zhCN, antdTheme }
  },
}
</script>
