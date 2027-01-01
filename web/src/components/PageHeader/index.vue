<template>
  <header class="page-header">
    <div class="brand">
      <ReadOutlined aria-hidden="true" />
      <span class="brand-text">{{ siteName }}</span>
      <span v-if="sourceRevision" class="source-version" :title="sourceRevision" aria-label="源码版本">{{ sourceRevision.slice(0, 8) }}</span>
    </div>
    <div class="actions">
      <ThemeControl />
      <a-tooltip v-if="hasLogout" placement="bottom">
        <template #title>
          <span>退出登录</span>
        </template>
        <a-button type="text" class="logout-btn" :loading="loggingOut" :disabled="loggingOut" @click="logoutOut">
          <LogoutOutlined aria-hidden="true" />
          <span>退出</span>
        </a-button>
      </a-tooltip>
    </div>
  </header>
</template>

<script>
import {
  ReadOutlined,
  LogoutOutlined
} from '@ant-design/icons-vue';
import { clearStoredCurrentUser, getStoredCurrentUser, getCurrentSessionRevision, useCurrentSessionRevision } from '../../utils/currentUser.js'
import { logout } from '../../api/TikuComponentApi.js'
import { useRouter } from 'vue-router';
import { defineComponent, nextTick, ref, watch } from 'vue';
import { siteName } from '../../utils/siteName.js'
import { isChunkLoadError } from '../../utils/chunkLoadRecovery'
import ThemeControl from '../ThemeControl'

export default defineComponent({
  name: 'PageHeader',
  props: {
    hasLogout: {
      type: Boolean,
      default: false
    }
  },
  setup() {
    const sourceRevision = (process.env.VUE_APP_SOURCE_REVISION || '').trim()
    const router = useRouter()
    const loggingOut = ref(false)
    const sessionRevision = useCurrentSessionRevision()
    let logoutAttempt = 0
    watch(sessionRevision, () => {
      logoutAttempt += 1
      loggingOut.value = false
    })
    const logoutOut = async () => {
      if (loggingOut.value) return
      const attempt = ++logoutAttempt
      const revision = getCurrentSessionRevision()
      const adminEntry = getStoredCurrentUser()?.adminEntry === true
      loggingOut.value = true
      try {
        try { await logout(adminEntry, { errorFeedback: 'local' }) } catch { /* still clear this local session */ }
        if (attempt !== logoutAttempt || revision !== getCurrentSessionRevision()) return
        clearStoredCurrentUser()
        // Let the protected view and any owned draft dialogs retire first.
        await nextTick()
        const destination = adminEntry ? '/admin-login' : '/login'
        if (!getStoredCurrentUser() && router?.currentRoute?.value?.path !== destination && typeof router?.replace === 'function') {
          try {
            await router.replace(destination)
          } catch (error) {
            if (isChunkLoadError(error)) window.location.replace(destination)
          }
        }
      } finally {
        if (attempt === logoutAttempt) loggingOut.value = false
      }
    }
    return {
      siteName,
      sourceRevision: /^[0-9a-f]{40}(?:[0-9a-f]{24})?$/i.test(sourceRevision) ? sourceRevision : '',
      loggingOut,
      logoutOut
    }
  },
  components: {
    ReadOutlined,
    LogoutOutlined,
    ThemeControl
  }
})
</script>

<style scoped>
.page-header {
  min-height: var(--layout-header-height);
  padding: 8px clamp(16px, 2.35vw, 44px);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 6px 24px;
  color: var(--text);
  background: var(--surface);
  border-bottom: 1px solid var(--border);
}
.brand, .actions, .logout-btn {
  display: flex;
  align-items: center;
  min-width: 0;
}
.brand {
  gap: var(--header-brand-gap);
  font-size: 19px;
  font-weight: 700;
  letter-spacing: .02em;
}
.brand > .anticon {
  display: inline-grid;
  place-items: center;
  width: 34px;
  height: 34px;
  flex-shrink: 0;
  color: var(--on-primary);
  background: var(--primary);
  border-radius: 10px;
}
.brand-text { overflow-wrap: anywhere; }
.source-version {
  padding: 2px 6px;
  border: 1px solid var(--border);
  border-radius: 5px;
  font: 11px/1.35 var(--console-mono);
  color: var(--text-muted);
  letter-spacing: 0;
}
.actions { flex-wrap: wrap; justify-content: flex-end; gap: var(--header-actions-gap); }
.logout-btn {
  gap: 6px;
  min-height: 40px;
  padding-inline: 12px;
  color: var(--text-muted);
  border-radius: var(--radius-control);
}
.logout-btn:hover, .logout-btn:focus-visible { color: var(--text); background: var(--hover); }
@media (max-width: 640px) {
  .page-header { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 4px 8px; padding-block: 10px 6px; }
  .brand { font-size: 17px; gap: 8px; }
  .brand > .anticon { width: 30px; height: 30px; border-radius: 8px; }
  .actions { display: contents; }
  .actions :deep(.theme-controls) { grid-row: 2; grid-column: 1 / -1; }
  .logout-btn { grid-row: 1; grid-column: 2; padding-inline: 6px; }
}
</style>
