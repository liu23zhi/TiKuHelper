import { createApp } from 'vue'
import App from './App.vue'
import { registerPublicUI, installConsoleUIGuard } from './publicUI'
import router from './router/router'
import { isChunkLoadError, showChunkLoadErrorToast } from './utils/chunkLoadRecovery'
import 'ant-design-vue/dist/reset.css'
import './styles/console.css'
import './styles/theme-tokens.css'
import './styles/swal-theme.css'

const app = registerPublicUI(createApp(App))
app.config.errorHandler = (err, _instance, info) => {
  if (isChunkLoadError(err)) {
    showChunkLoadErrorToast()
    return
  }
  console.error('[App Error]', info, err)
}
if (typeof window !== 'undefined') {
  window.addEventListener('unhandledrejection', (event) => {
    if (isChunkLoadError(event?.reason)) {
      showChunkLoadErrorToast()
    }
  })
}
installConsoleUIGuard(app, router)
app.use(router);
app.mount('#app')
