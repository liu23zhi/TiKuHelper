<template>
  <PageHeader/>
  <main class="auth-main">
    <router-view :key="$route.path" />
  </main>
  <PageFoot/>
</template>

<script>
import PageHeader from '../components/PageHeader'
import PageFoot from '../components/PageFoot'
import { useRouter } from 'vue-router';
import { getStoredCurrentUser, resolveHomePath } from '../utils/currentUser'
export default {
  name: 'LoginLayout',
  setup(){
    const router = useRouter()
    const currentUser = getStoredCurrentUser()
    if (currentUser && router.currentRoute.value.name !== 'admin-login') {
      Promise.resolve(router.push(resolveHomePath(currentUser))).catch(() => {})
    }
  },
  components:{
    PageHeader,
    PageFoot
  }
}
</script>

<style scoped>

.auth-main {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: calc(100vh - 88px);
  min-height: calc(100svh - 88px);
  padding: clamp(28px, 6vh, 72px) 24px;
  background: var(--bg);
}
.auth-main :deep(.auth-shell) {
  width: min(1000px, 100%);
  min-width: 0;
  color: var(--text);
}
.auth-main :deep(.auth-card) {
  display: grid;
  grid-template-columns: minmax(0, .88fr) minmax(0, 1fr);
  align-items: stretch;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 22px;
  box-shadow: var(--shadow-2);
}
.auth-main :deep(.hero) {
  --intro-pad: clamp(28px, 3.5vw, 48px);
  padding: var(--intro-pad);
  padding-bottom: 0;
  background: linear-gradient(150deg, #282828, #121212 75%);
  color: #fff;
  border-radius: 21px 0 0 21px;
  overflow-wrap: anywhere;
}
.auth-main :deep(.hero)::after {
  content: '';
  display: block;
  height: clamp(144px, 13vw, 190px);
  margin: 26px calc(-1 * var(--intro-pad)) 4px;
  background: url('../assets/pages.svg') center bottom / 100% 100% no-repeat;
}
.auth-main :deep(.hero-badge) {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 22px;
  color: #ddd;
  font-size: 13px;
  font-weight: 500;
  letter-spacing: .12em;
}
.auth-main :deep(.hero-badge)::before {
  content: '';
  width: 24px;
  height: 1px;
  background: currentColor;
}
.auth-main :deep(.hero h1) {
  margin: 0;
  color: inherit;
  font-size: clamp(30px, 3.1vw, 44px);
  font-weight: 700;
  line-height: 1.32;
  text-wrap: balance;
}
.auth-main :deep(.hero p) {
  margin: 14px 0 0;
  color: #cfcfcf;
  font-size: 14px;
  line-height: 1.8;
}
.auth-main :deep(.auth-guide) {
  display: grid;
  gap: 22px;
  margin: 32px 0 0;
  padding-top: 26px;
  border-top: 1px solid rgba(255,255,255,.18);
}
.auth-main :deep(.auth-guide dt) { color: inherit; margin-bottom: 5px; font-size: 15px; font-weight: 600; }
.auth-main :deep(.auth-guide dd) { margin: 0; color: #bcbcbc; font-size: 13px; line-height: 1.7; }
.auth-main :deep(.form-card) {
  display: flex;
  flex-direction: column;
  justify-content: center;
  min-width: 0;
  border: 0;
  border-radius: 0 21px 21px 0;
  background: var(--surface);
  box-shadow: none;
}
.auth-main :deep(.form-card > .ant-card-body) { padding: clamp(28px, 3.4vw, 52px); }
.auth-main :deep(.form-header) { margin-bottom: 24px; }
.auth-main :deep(.form-title) { margin: 0; color: var(--text); font-size: 26px; font-weight: 650; line-height: 1.4; }
.auth-main :deep(.form-subtitle) { margin-top: 6px; color: var(--text-muted); font-size: 14px; line-height: 1.65; }
.auth-main :deep(.form .ant-form-item) { margin-bottom: 20px; }
.auth-main :deep(.form .ant-input-affix-wrapper-lg),
.auth-main :deep(.form input.ant-input-lg) { font-size: 14px; }
.auth-main :deep(.form .ant-input-affix-wrapper-lg) { min-height: var(--control-touch-min); }
.auth-main :deep(.form .ant-input-prefix) { margin-inline-end: 10px; }
.auth-main :deep(.form .ant-input-password-icon) {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 26px;
  min-height: 26px;
  padding: 0;
  color: var(--text-muted);
  background: transparent;
  border: 0;
  border-radius: 5px;
}
.auth-main :deep(.form .ant-input-password-icon:hover) { background: var(--hover); color: var(--text); }
.auth-main :deep(.sms-code-row) { display: flex; gap: 8px; }
.auth-main :deep(.sms-code-row > .ant-input-affix-wrapper) { flex: 1; min-width: 0; }
.auth-main :deep(.sms-code-row > .ant-btn) { flex-shrink: 0; height: var(--control-touch-min); }
.auth-main :deep(.submit-button),
.auth-main :deep(.secondary-button) {
  min-height: var(--control-touch-min);
  border-radius: var(--radius-control);
  font-size: 15px;
  font-weight: 600;
}
.auth-main :deep(.submit-button:disabled) {
  background: var(--selected);
  border-color: var(--selected);
  color: var(--text-muted);
}
.auth-main :deep(.auth-actions) {
  display: grid;
  gap: 10px 18px;
  align-items: center;
  margin-top: 24px;
  padding-top: 22px;
  border-top: 1px solid var(--border);
}
.auth-main :deep(.auth-actions:has(> .action-title + .secondary-button)) {
  grid-template-columns: minmax(0, 1fr) auto;
}
.auth-main :deep(.auth-actions:has(> .action-title + .secondary-button) .secondary-button) {
  font-size: 14px;
  min-width: 120px;
}
.auth-main :deep(.action-title) { color: var(--text-muted); font-size: 14px; }
.auth-main :deep(.action-subtitle) { margin: 0; color: var(--text-muted); font-size: 13px; line-height: 1.7; }

.auth-main :deep(.wechat-qrcode-frame) {
  width: min(220px, 100%);
  aspect-ratio: 1;
  margin: 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  border: 1px solid var(--console-border, var(--border));
  border-radius: 8px;
  background: var(--surface);
}

.auth-main :deep(.wechat-qrcode-frame img) {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: var(--qr-surface);
}

.auth-main :deep(.wechat-qrcode-empty),
.auth-main :deep(.wechat-status) {
  color: var(--console-muted, var(--text-muted));
  font-size: 13px;
  text-align: center;
  line-height: 1.7;
  overflow-wrap: anywhere;
}

.auth-main :deep(.form-section-heading) {
  margin: 4px 0 16px;
  color: var(--console-text, var(--text));
  font-size: 14px;
  font-weight: 600;
}

.auth-main :deep(.login-mode-switch) {
  display: flex;
  width: 100%;
  gap: 3px;
  padding: 4px;
  margin-bottom: 22px;
  border-radius: 11px;
  background: var(--surface-subtle);
}
.auth-main :deep(.login-mode-switch .ant-radio-button-wrapper) {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  justify-content: center;
  min-width: 0;
  height: auto;
  min-height: 36px;
  padding: 6px 5px;
  border: 1px solid transparent;
  border-radius: 8px;
  background: transparent;
  text-align: center;
  font-size: 13px;
  line-height: 1.5;
  white-space: normal;
  color: var(--text-muted);
}
.auth-main :deep(.login-mode-switch .ant-radio-button-wrapper)::before { display: none; }
.auth-main :deep(.login-mode-switch .ant-radio-button-wrapper:hover) { color: var(--text); }
.auth-main :deep(.login-mode-switch .ant-radio-button-wrapper-checked:not(.ant-radio-button-wrapper-disabled)) {
  color: var(--text);
  background: var(--surface);
  border-color: var(--border);
  box-shadow: var(--shadow-1);
  font-weight: 600;
}
.auth-main :deep(.ant-radio-button-wrapper:has(input:focus-visible)) {
  outline: 2px solid var(--focus);
  outline-offset: 1px;
}

.auth-main :deep(.wechat-login-panel) {
  display: grid;
  gap: 14px;
  margin-bottom: 20px;
}

.auth-main :deep(.wechat-login-panel .wechat-mode-switch),
.auth-main :deep(.wechat-register-panel .ant-radio-group) {
  width: 100%;
  display: flex;
}

.auth-main :deep(.wechat-login-panel .ant-radio-button-wrapper),
.auth-main :deep(.wechat-register-panel .ant-radio-button-wrapper) {
  flex: 1;
  text-align: center;
}

.auth-main :deep(.wechat-register-panel) {
  margin: 8px 0 20px;
  padding: 18px;
  border: 1px solid var(--console-border, var(--border));
  border-radius: 8px;
  background: var(--console-subtle);
}

.auth-main :deep(.wechat-register-intro),
.auth-main :deep(.wechat-register-actions) {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  color: var(--console-muted, var(--text-muted));
  font-size: 13px;
}

.auth-main :deep(.wechat-register-panel .wechat-qrcode-frame) {
  width: min(180px, 100%);
  margin: 14px auto 10px;
}

.auth-main :deep(.wechat-register-panel .wechat-status) {
  margin: 8px 0 12px;
}

.auth-main :deep(.wechat-register-staged) {
  color: var(--success-fg);
}

.auth-main :deep(.register-alert),
.auth-main :deep(.bind-alert) {
  margin: 0 0 16px;
  border-radius: 8px;
}

@media (max-width: 840px) {
  .auth-main { min-height: auto; align-items: flex-start; padding: 24px 16px; }
  .auth-main :deep(.auth-shell) { max-width: 560px; }
  .auth-main :deep(.auth-card) { grid-template-columns: minmax(0, 1fr); border-radius: 17px; }
  .auth-main :deep(.hero) { padding: 22px 24px; border-radius: 16px 16px 0 0; }
  .auth-main :deep(.hero)::after { display: none; }
  .auth-main :deep(.hero-badge) { margin-bottom: 6px; font-size: 12px; }
  .auth-main :deep(.hero h1) { font-size: 26px; }
  .auth-main :deep(.hero p) { margin-top: 6px; font-size: 13px; line-height: 1.55; }
  .auth-main :deep(.auth-guide) { grid-template-columns: repeat(auto-fit, minmax(min(125px, 100%), 1fr)); gap: 12px; margin-top: 14px; padding-top: 14px; }
  .auth-main :deep(.auth-guide dt) { font-size: 13px; margin-bottom: 3px; }
  .auth-main :deep(.auth-guide dd) { font-size: 12px; line-height: 1.55; }
  .auth-main :deep(.form-card) { border-radius: 0 0 16px 16px; }
  .auth-main :deep(.form-card > .ant-card-body) { padding: 24px; }
  .auth-main :deep(.form-title) { font-size: 22px; }
  .auth-main :deep(.form-subtitle) { font-size: 13px; }
  .auth-main :deep(.form-header),
  .auth-main :deep(.login-mode-switch),
  .auth-main :deep(.form .ant-form-item) { margin-bottom: 16px; }
  .auth-main :deep(.auth-actions) { margin-top: 16px; padding-top: 16px; }
  .auth-main :deep(.wechat-register-panel) { padding: 14px; }
  .auth-main :deep(.wechat-register-intro),
  .auth-main :deep(.wechat-register-actions) { align-items: flex-start; flex-direction: column; }
}
@media (max-width: 460px) {
  .auth-main { padding: 14px 12px; }
  .auth-main :deep(.hero), .auth-main :deep(.form-card > .ant-card-body) { padding: 18px; }
  .auth-main :deep(.login-mode-switch .ant-radio-button-wrapper) { font-size: 12px; padding-inline: 3px; }
}
@media (max-width: 380px) {
  .auth-main :deep(.sms-code-row) { flex-direction: column; }
  .auth-main :deep(.auth-guide) { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .auth-main :deep(.auth-guide > :only-child) { grid-column: 1 / -1; }
  .auth-main :deep(.login-mode-switch) { gap: 1px; padding-inline: 2px; }
}
</style>
