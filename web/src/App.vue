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
import { computed, defineAsyncComponent, h, onBeforeUnmount, onMounted, provide, ref, watch } from 'vue'
import { ConfigProvider, theme } from 'ant-design-vue'
import zhCN from 'ant-design-vue/lib/locale/zh_CN'
import { createThemeController, THEME_CONTROLLER_KEY } from './utils/themeMode.mjs'
import { getPublicRegisterStatus } from './api/TikuComponentApi'
import { applySiteName } from './utils/siteName'
import { installLegacyFormFallback } from './utils/legacyFormAccessibility.mjs'

// Login and public support need no gate. The protected router view is a slot
// of the gate, so a slow or failed download cannot expose the page.
const WebAgreementGate = defineAsyncComponent({
  loader: () => import(/* webpackChunkName: "web-agreement" */ './components/WebAgreementGate.vue'),
  loadingComponent: () => h('p', { role: 'status' }, '正在加载用户协议…'),
  errorComponent: () => h('p', { role: 'alert' }, '用户协议加载失败，请刷新页面重试。'),
})

export default {
  name: 'App',
  components: { AConfigProvider: ConfigProvider, WebAgreementGate },
  setup() {
    let stopLegacyForms = () => {}
    const controller = createThemeController()
    provide(THEME_CONTROLLER_KEY, controller)
    const themeState = ref(controller.getState())
    const stopTheme = controller.subscribe(state => { themeState.value = state })
    const motionState = ref(controller.getMotionState())
    const stopMotion = controller.subscribeMotion(state => { motionState.value = state })
    // data-motion is written by the controller itself on every apply() so the
    // attribute, the stored choice, and the OS signal can never drift apart;
    // App.vue only owns the controller lifetime and its reactive mirror.
    watch(motionState, next => {
      if (typeof document === 'undefined') return
      document.documentElement.dataset.motion = next.mode
    }, { immediate: true, deep: true })
    const antdTheme = computed(() => {
      const dark = themeState.value.resolved === 'dark'
      return {
        algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm,
        token: {
          colorPrimary: dark ? '#69A9FF' : '#0066CC',
          colorBgBase: dark ? '#111113' : '#F5F5F7',
          colorBgContainer: dark ? '#1C1C1E' : '#FFFFFF',
          colorBgElevated: dark ? '#242426' : '#FFFFFF',
          colorText: dark ? '#F5F5F7' : '#1D1D1F',
          colorTextSecondary: dark ? '#A1A1AA' : '#5F6368',
          colorBorder: dark ? '#48484F' : '#D8DADF',
          borderRadius: 8,
        },
      }
    })
    onBeforeUnmount(() => { stopLegacyForms(); stopTheme(); stopMotion(); controller.dispose() })
    onMounted(() => {
      if (typeof document !== 'undefined') stopLegacyForms = installLegacyFormFallback(document.body)
      getPublicRegisterStatus().then((res) => {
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

<style>
html,
body {
  min-height: 100%;
}

body.swal2-height-auto {
  height: auto !important;
}

#app {
  font-family: Avenir, Helvetica, Arial, sans-serif;
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
  color: var(--console-text);
  height: 100%;
  background-color: var(--console-canvas);
}
</style>
