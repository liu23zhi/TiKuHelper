<template>
  <nav class="sider-menu-wrap" :class="{ 'is-collapsed': collapsed, 'is-mobile': mobile }" :aria-label="isAdmin ? '管理导航' : '用户导航'">
    <div class="menu-heading">
      <div v-if="!collapsed" class="menu-title">{{ isAdmin ? '管理导航' : '用户导航' }}</div>
      <div v-if="!collapsed" class="menu-subtitle">
        {{ isAdmin ? '管理题库、AI 搜索、用户和账单' : '管理个人记录、充值、令牌和账单' }}
      </div>
    </div>
    <a-menu
      :key="accountBanned ? 'appeal' : isAdmin ? 'admin' : 'user'"
      :id="navigationId"
      mode="inline"
      :theme="resolvedTheme"
      :inline-collapsed="collapsed"
      v-model:selectedKeys="selectedKeys"
      @click="handleSelect"
      class="menu"
    >
      <template v-for="section in menuSections" :key="section.key">
        <!-- 管理员看到两个带标题的分区；普通用户只有一个不带标题的扁平列表。 -->
        <a-menu-item-group v-if="section.title" :data-menu-section="section.key">
          <template #title>
            <span class="menu-section-title">{{ section.title }}</span>
          </template>
          <!--
            ⚠️ menu-item 的 key 必须带分区前缀：DUAL_ENTRY_KEYS 会让同一个
            `item.key` 同时出现在 shared 与 admin-only 两个分区里，只用 key 会
            触发 Vue 的重复 key 警告，且 a-menu 的选中态会同时高亮两行。
            跳转仍用 item.key（见 href 与 handleSelect 的 data-menu-key）。
          -->
          <a-menu-item
            v-for="item in section.items"
            :key="section.key + ':' + item.key"
            :data-menu-key="item.key"
          >
            <template #icon>
              <component :is="item.icon" />
            </template>
            <span class="menu-label"><a class="navigation-link" :href="'/' + item.key" @click="handleLinkClick">{{ item.label }}</a></span>
          </a-menu-item>
        </a-menu-item-group>
        <template v-else>
          <a-menu-item v-for="item in section.items" :key="item.key">
            <template #icon>
              <component :is="item.icon" />
            </template>
            <span class="menu-label"><a class="navigation-link" :href="'/' + item.key" @click="handleLinkClick">{{ item.label }}</a></span>
          </a-menu-item>
        </template>
      </template>
    </a-menu>
    <a-button
      v-if="showCollapse"
      type="text"
      class="collapse-button"
      :class="{ 'is-collapsed': collapsed }"
      :aria-expanded="!collapsed"
      :aria-controls="navigationId"
      :aria-label="collapsed ? '展开侧边栏' : '折叠侧边栏'"
      :title="collapsed ? '展开侧边栏' : '折叠侧边栏'"
      @click="$emit('toggle')"
    >
      <component :is="collapsed ? MenuUnfoldOutlined : MenuFoldOutlined" class="collapse-button-icon" />
      <span v-if="!collapsed" class="collapse-button-label">折叠侧边栏</span>
    </a-button>
  </nav>
</template>
<script>
import { defineComponent, computed, inject, onBeforeUnmount, ref, watch } from 'vue';
import { useRouter, useRoute, isNavigationFailure, NavigationFailureType } from 'vue-router';
import { message } from 'ant-design-vue';
import {
  UserOutlined,
  PieChartOutlined,
  DownloadOutlined,
  TeamOutlined,
  GlobalOutlined,
  PhoneOutlined,
  FileTextOutlined,
  SettingOutlined,
  RobotOutlined,
  ToolOutlined,
  SafetyCertificateOutlined,
  AccountBookOutlined,
  CreditCardOutlined,
  CodeOutlined,
  DatabaseOutlined,
  InboxOutlined,
  GiftOutlined,
  ShareAltOutlined,
  StarOutlined,
  StopOutlined,
  ApartmentOutlined,
  TrophyOutlined,
  WechatOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  KeyOutlined,
  CloudServerOutlined,
} from '@ant-design/icons-vue';
// 单独一行引入（不并入上面那个 import 块）：serviceStatusPageSource.test.mjs 用
// /CloudServerOutlined,?\s*\n\} from '@ant-design\/icons-vue'/ 钉住「服务器状态」图标
// 必须紧邻 import 块末尾，往那块里插任何新图标都会让那条断言假红。
// 这不是绕过检查 —— 那条断言的语义是「CloudServerOutlined 确实被引入」，单独 import 同样满足。
import { LaptopOutlined } from '@ant-design/icons-vue';
import { isAdminUser } from '../../utils/currentUser';
import { useReviewRebateAvailability } from '../../utils/reviewRebateAvailability';
import { THEME_CONTROLLER_KEY } from '../../utils/themeMode.mjs';

const ADMIN_MENU_ITEMS = [
  { key: 'profile', label: '个人中心', icon: UserOutlined },
  // 「我的设备」是**账号权益页**，不是运营页：设备上限由 users.level_id → user_levels.device_limit
  // 计算，管理员自己同样有上限、同样会被挡在外面（137 §5 第 6 步的文案就是
  // 「请到「我的设备」移除不用的设备」）。因此它必须与 USER_MENU_ITEMS 里同 key 的那项
  // 构成 shared 组的双入口 —— 只登记在 USER_MENU_ITEMS 会让管理员完全没有自助入口，
  // 只能去「设备管理」页对全站设备操作，既越权也找不到自己那台。
  //
  // ⚠️ 与 device-admin 的分工不能混：这是「我自己的设备」，device-admin 是「全站设备」。
  // 前者任何角色都可进（后端 /user/devices* 恒取当前登录用户），后者仅管理员。
  { key: 'my-devices', label: '我的设备', icon: LaptopOutlined },
  { key: 'component', label: '题库总览', icon: PieChartOutlined },
  { key: 'import', label: '智能导入', icon: DownloadOutlined },
  { key: 'user-usage', label: '个人使用', icon: CreditCardOutlined },
  // ⚠️ 用户端也有、且**语义不同**的两个入口，管理端必须同时保留两份（各自独立路由）：
  //   tickets         → 工单反馈（viewMode='self'）    /  ticket-admin → 工单管理（viewMode='admin'）
  //   scripts         → 我的脚本（'self'）             /  script-admin → 脚本管理（'admin'）
  // 它们按 key 自然分到 shared / admin-only 两个分区：
  // 用户端那份进「普通用户可见」组（文案取用户端），管理端那份进「仅管理员可见」组。
  { key: 'tickets', label: '工单反馈', icon: FileTextOutlined },
  { key: 'userlist', label: '用户管理', icon: TeamOutlined },
  // 用户画像（98 §0）。仅管理员：全站行为聚合，普通用户直接敲 URL 会被 router 跳回首页。
  { key: 'user-portrait', label: '用户画像', icon: PieChartOutlined },
  // 风控告警（96 / 118 §2）。只读页，处置仍去黑名单/封禁。
  { key: 'risk-admin', label: '风控告警', icon: StopOutlined },
  // 已归档账号管理（task_doc/76 §3.2.3）：管理员删除与用户注销的账号都归到这里。
  { key: 'archived-users', label: '已归档账号', icon: InboxOutlined },
  { key: 'loglist', label: '日志列表', icon: FileTextOutlined },
  { key: 'extension-logs', label: '客户端诊断日志', icon: FileTextOutlined },
  { key: 'agreement-admin', label: '用户协议管理', icon: FileTextOutlined },
  // 充值记录：**仅管理员**。它是充值订单的运营视图（含改状态、退款入口），
  // 普通用户看的是「个人使用 → 账单流水」（自己的消费与入账明细）。
  // 2026-11-19 修正：它原先同时出现在用户菜单里，两侧共用同一个 key，
  // 导致「仅管理员可见」的入口被普通用户看到 —— 见下方 USER_MENU_ITEMS。
  { key: 'recharge-orders', label: '充值记录', icon: CreditCardOutlined },
  { key: 'billing-admin', label: '账单明细', icon: AccountBookOutlined },
  { key: 'ip-location-cache', label: 'IP 归属地信息管理', icon: GlobalOutlined },
  { key: 'ip-segments', label: 'IP 段归属管理', icon: ApartmentOutlined },
  { key: 'phone-location-cache', label: '手机号归属地信息管理', icon: PhoneOutlined },
  // 绑定历史两页（task_doc/70 §3.6）：同一组件的两个入口，只差 route.meta.bindingKind。
  { key: 'wechat-bindings', label: '微信绑定历史', icon: WechatOutlined },
  { key: 'phone-bindings', label: '手机号绑定历史', icon: PhoneOutlined },
  { key: 'search-account-config', label: '默认账号配置', icon: SettingOutlined },
  { key: 'ai-search-config', label: 'AI 搜索配置', icon: RobotOutlined },
  { key: 'ocr-cache', label: 'OCR 缓存管理', icon: FileTextOutlined },
  // 敏感词检测记录（T-27）。紧跟 ocr-cache：两者都是「缓存命中情况」类只读页。
  { key: 'sensitive-word', label: '敏感词检测记录', icon: FileTextOutlined },
  { key: 'user-exam-tool', label: '客户端数据库工具', icon: DatabaseOutlined },
  // 「赠送记录」= 注册赠送 / 评价返现 / 邀请返佣 / 充值赠金 四类聚合（Q75-1）。
  // 路由 key 仍是 referral-rebates：改名只动用户可见文案，不动路由名与权限注册。
  { key: 'referral-rebates', label: '赠送记录', icon: GiftOutlined },
  { key: 'review-rebate-admin', label: '评价返现管理', icon: StarOutlined },
  { key: 'my-referral', label: '我的邀请', icon: ShareAltOutlined },
  { key: 'referral-invites', label: '邀请码管理', icon: ShareAltOutlined },
  { key: 'review-rebate', label: '评价返现', icon: StarOutlined },
  { key: 'blacklist', label: '黑名单管理', icon: StopOutlined },
  // 白名单（T-04 / T-05）。紧跟黑名单：两者规则结构相同，管理员要能并排看。
  { key: 'whitelist', label: '白名单管理', icon: SafetyCertificateOutlined },
  // 账号封禁（121 §4.8 / 121 决策 6）。与黑/白名单并列：三者都是风控入口，
  // 但封禁按**账号**，前两者按 IP/手机号/微信。
  // ⚠️ 只登记在 ADMIN_MENU_ITEMS，**绝不加进 USER_MENU_ITEMS**：
  // 普通用户能看到「账号封禁」入口本身就是信息泄漏（暴露了封禁机制的存在与入口）。
  { key: 'user-bans', label: '账号封禁', icon: StopOutlined },
  // 设备管理（137 §9.2）：能看到全站设备与所属账号、能强制解绑、能全局封禁 device_id。
  // ⚠️ 只登记在 ADMIN_MENU_ITEMS，绝不加进 USER_MENU_ITEMS：
  // 「能封禁任何人设备」是最高危的运营动作之一，普通用户看到入口本身就是信息泄漏。
  { key: 'device-admin', label: '设备管理', icon: LaptopOutlined },
  // 敏感图片检测（Q1）与工单图片缓存（T-12）相邻：前者判违规、后者管存储，
  // 是同一份附件的两个视角。
  { key: 'sensitive-image', label: '敏感图片检测', icon: FileTextOutlined },
  { key: 'ticket-image-cache', label: '工单图片缓存', icon: DatabaseOutlined },
  // 等级与充值阶梯（94-*.md §2 C1/C2）：等级门槛 + 补贴档位都在这一页。
  { key: 'user-levels', label: '等级与充值阶梯', icon: TrophyOutlined },
  { key: 'system-settings', label: '系统管理', icon: ToolOutlined },
  { key: 'extension-updates', label: '扩展更新', icon: DownloadOutlined },
  // 令牌管理是独立路由 token-admin（见 router 的 viewMode 说明），不是 my-tokens 的别名。
  // 「我的令牌」= 当前账号自己的令牌（viewMode='self'）；
  // 「令牌管理」= 全站令牌（viewMode='admin'，登记在 ADMIN_ONLY_ROUTE_NAMES）。
  { key: 'my-tokens', label: '我的令牌', icon: SafetyCertificateOutlined },
  { key: 'token-admin', label: '令牌管理', icon: SafetyCertificateOutlined },
  // 脚本管理是独立路由 script-admin（见 router 的 viewMode 说明），不是 scripts 的别名。
  { key: 'scripts', label: '我的脚本', icon: CodeOutlined },
  { key: 'script-admin', label: '脚本管理', icon: CodeOutlined },
  // 脚本一次性激活码：与「脚本管理」相邻 —— 都是脚本运营入口。
  // 只进 ADMIN_MENU_ITEMS，**不进** USER_MENU_ITEMS（用户侧看到的是
  // 「我的脚本」里的购买/兑换，不是管理员预生成的这批码）。
  { key: 'script-activation-codes', label: '脚本激活码', icon: KeyOutlined },
  // 「工单管理」是**独立路由**（ticket-admin），不是 tickets 的别名。
  //
  // 为什么必须独立路由（2026-11-14 用户实测报出）：
  // 两个入口曾共用 `tickets` 路由，而 Tickets 组件只按角色判视图 ⇒
  // 管理员在「普通用户可见」区点「工单反馈」看到的却是管理视图，
  // 「工单管理」那个入口也无法被单独的 selectedKeys 选中（同一 key）。
  // 现在 `tickets` → meta.viewMode='self'（用户视图），
  // `ticket-admin` → meta.viewMode='admin'（管理视图），两个 name、两个 key。
  { key: 'ticket-admin', label: '工单管理', icon: FileTextOutlined },
  // 服务器状态（用户诉求：「请在侧边栏新增服务器状态，权限为普通用户可见」）。
  // 同时登记在 USER_MENU_ITEMS 与 ADMIN_MENU_ITEMS：这是**同一条路由的两侧入口**
  // （普通用户的「普通用户可见」组 + 管理员侧的共享组），而不是 ticket-admin 那种
  // 「两个路由、两个视图」的成对关系 —— 本页没有管理员专属视图，两侧看到同一份摘要。
  // ⚠️ 因此它**不是** ADMIN_ONLY_ROUTE_NAMES 的成员。
  { key: 'service-status', label: '服务器状态', icon: CloudServerOutlined },
  { key: 'service-status-admin', label: '服务器状态详情', icon: CloudServerOutlined },
]

const USER_MENU_ITEMS = [
  { key: 'profile', label: '个人中心', icon: UserOutlined },
  { key: 'my-devices', label: '我的设备', icon: LaptopOutlined },
  { key: 'user-usage', label: '个人使用', icon: CreditCardOutlined },
  { key: 'my-tokens', label: '我的令牌', icon: SafetyCertificateOutlined },
  { key: 'scripts', label: '我的脚本', icon: CodeOutlined },
  // 2026-11-19：普通用户**不再**有独立的「充值记录」入口。
  // 原因：该页是运营视图（订单状态管理 + 退款），不属于自助功能；
  // 用户想看的「我充了多少钱、什么时候到账」在「个人使用 → 账单流水」里，
  // 那里按账本口径展示每一笔入账，比订单表更准确（含赠送与消费冲抵）。
  { key: 'my-referral', label: '我的邀请', icon: ShareAltOutlined },
  { key: 'review-rebate', label: '评价返现', icon: StarOutlined },
  { key: 'tickets', label: '工单反馈', icon: FileTextOutlined },
  // 服务器状态：普通用户可见（用户诉求原文）。
  // 与 ADMIN_MENU_ITEMS 里同 key 的那一项构成 shared 组，文案必须与这里一致。
  { key: 'service-status', label: '服务器状态', icon: CloudServerOutlined },
]

// 普通用户可见组从 USER_MENU_ITEMS 派生：手抄一份清单会在新增页面时漂移，
// 所以只用 USER_MENU_ITEMS 的 key 集合做过滤，key 是唯一判据。
// >>> sidebar-section-derivation (sidebarSectionSource.test.mjs 依赖此段原文执行，改动请同步该测试)
const USER_MENU_KEYS = new Set(USER_MENU_ITEMS.map((item) => item.key))

// 分区标题（task_doc/123：普通用户可见区 / 仅管理员可见区）。
const ADMIN_SECTION_TITLES = {
  shared: '普通用户可见',
  adminOnly: '仅管理员可见',
}

// 管理员侧边栏两个分区（彻底分开，无重叠）：
//   shared    = ADMIN ∩ USER —— 文案取**用户端**的（告诉管理员「普通用户看到的叫什么」）
//   adminOnly = ADMIN ∖ USER —— 文案取**管理端**的
//
// ⚠️ 2026-11-14 用户实测报出的缺陷与最终修法（务必看完再改）：
//
// 用户原话：「我希望的侧边栏是普通用户可见和仅管理员可见彻底分开。现在的工单反馈，
// 但对管理员来说就是工单·管理，我希望的是正常显示这两个页面在管理员那，
// 而不是只显示一。」
//
// 第一版修法是「让同一个 key 同时进两个分区」（DUAL_ENTRY_KEYS），**被用户否掉了**：
// 「管理员在普通用户可见点击工单反馈，看到的却是工单管理的页面；
//   仅管理员可见的工单管理却不可选中。」
//
// 根因：两个入口共用同一个 route.name，而页面组件只按**角色**判视图模式
// （`isAdmin = isAdminUser(currentUser)`）⇒ 管理员点哪个入口都是管理视图；
// 同一个 key 出现在两处也让 selectedKeys 无法区分，管理端那一行永远选不中。
//
// 正确修法是**拆路由**，不是拆文案：
//   tickets（viewMode='self'）  ↔  ticket-admin（viewMode='admin'）
//   scripts（viewMode='self'）  ↔  script-admin（viewMode='admin'）
//   账单：用户侧入口已并入「个人使用 → 账单流水」，只剩 billing-admin 一个入口。
// 页面组件读 route.meta.viewMode 决定渲染哪个视图，与角色解耦。
//
// ⇒ 于是两个分区**重新回到严格互斥**：同一个 key 不会再出现两次，
// 用户端的 key 在 shared 区（用户文案），管理端的 key 在 adminOnly 区（管理文案）。
const USER_MENU_BY_KEY = new Map(USER_MENU_ITEMS.map((item) => [item.key, item]))
/** sharedSectionItem 取管理端顺序 + 用户端文案，两者都不丢。 */
const sharedSectionItem = (adminItem) => {
  const userItem = USER_MENU_BY_KEY.get(adminItem.key)
  // 理论上 shared 组里每一项都必然在 USER_MENU_ITEMS 里（filter 保证），
  // 这里仍做兜底而不是断言：渲染期抛错会让整个侧边栏白屏。
  return userItem ? { ...adminItem, label: userItem.label } : adminItem
}
const ADMIN_MENU_SECTIONS = [
  {
    key: 'shared',
    title: ADMIN_SECTION_TITLES.shared,
    items: ADMIN_MENU_ITEMS.filter((item) => USER_MENU_KEYS.has(item.key)).map(sharedSectionItem),
  },
  {
    key: 'admin-only',
    title: ADMIN_SECTION_TITLES.adminOnly,
    items: ADMIN_MENU_ITEMS.filter((item) => !USER_MENU_KEYS.has(item.key)),
  },
]

// 普通用户仍然只有一个无标题的扁平列表：不出现任何分区标题。
const USER_MENU_SECTIONS = [{ key: 'user', title: '', items: USER_MENU_ITEMS }]
// <<< sidebar-section-derivation

export default defineComponent({
  name: 'SiderMenu',
  props: {
    currentUser: {
      type: Object,
      default: null,
    },
    collapsed: {
      type: Boolean,
      default: false,
    },
    mobile: { type: Boolean, default: false },
    showCollapse: { type: Boolean, default: true },
    navigationId: { type: String, default: 'portal-navigation' },
  },
  emits: ['toggle', 'navigate', 'navigation-settled'],
  setup(props, { emit }) {
    const router = useRouter();
    const route = useRoute();
    const selectedKeys = ref([]);
    const themeController = inject(THEME_CONTROLLER_KEY, null);
    const resolvedTheme = ref(themeController?.getState().resolved || 'light');
    const unsubscribeTheme = themeController?.subscribe(state => { resolvedTheme.value = state.resolved; });
    let navigationActive = true;
    let navigationIntent = 0;
    onBeforeUnmount(() => {
      navigationActive = false;
      navigationIntent += 1;
      unsubscribeTheme?.();
    });
    const isAdmin = computed(() => isAdminUser(props.currentUser));
    const accountBanned = computed(() => String(props.currentUser?.status || '').toLowerCase() === 'banned');
    const restrictedRecoveryRoutes = new Set(['blacklist', 'whitelist', 'user-bans', 'device-admin'])
    const reviewRebateEnabled = useReviewRebateAvailability(() =>
      props.currentUser?.adminEntry && restrictedRecoveryRoutes.has(String(route.name || '')) ? null : props.currentUser);
    const visibleMenuItems = computed(() => {
      if (accountBanned.value) return USER_MENU_ITEMS.filter(item => item.key === 'tickets');
      const items = isAdmin.value ? ADMIN_MENU_ITEMS : USER_MENU_ITEMS;
      return items.filter(item => item.key !== 'review-rebate' || reviewRebateEnabled.value);
    });
    const menuSections = computed(() => {
      if (accountBanned.value) return [{ key: 'appeal', title: '', items: visibleMenuItems.value }];
      const sections = isAdmin.value ? ADMIN_MENU_SECTIONS : USER_MENU_SECTIONS;
      const visibleKeys = new Set(visibleMenuItems.value.map(item => item.key));
      return sections.map(section => ({ ...section, items: section.items.filter(item => visibleKeys.has(item.key)) }));
    });

    // 分区里 menu-item 的 key 带分区前缀（见模板注释），选中态要还原成真实 key。
    const REAL_KEY_SEPARATOR = ':';
    const keysOfSection = (group) => (group.items || []).map((item) => item.key);
    const selectedKeyFor = (realKey) => {
      const section = (menuSections.value || []).find((group) => keysOfSection(group).includes(realKey));
      // Only the grouped menu template prefixes item keys.
      return section?.title ? section.key + REAL_KEY_SEPARATOR + realKey : realKey;
    };

    const syncSelectedKeys = () => {
      // Ticket details use the same route name as their list. A trailing
      // slash or a detail ID should never become the active menu key.
      const name = String(route.name || '');
      const currentKey = visibleMenuItems.value.some(item => item.key === name)
        ? name
        : String(route.path || '').split('/').filter(Boolean).pop();
      const matched = visibleMenuItems.value.some((item) => item.key === currentKey)
        ? currentKey
        : visibleMenuItems.value[0]?.key;
      selectedKeys.value = matched ? [selectedKeyFor(matched)] : [];
    };

    watch(
      () => [route.path, isAdmin.value, accountBanned.value, visibleMenuItems.value.map((item) => item.key).join(',')],
      syncSelectedKeys,
      { immediate: true }
    );

    const handleSelect = async ({ key, domEvent }) => {
      // a-menu 回传的是带分区前缀的 key，取回真实 key 再做权限判定与跳转。
      const realKey = String(key || '').includes(REAL_KEY_SEPARATOR)
        ? String(key).slice(String(key).indexOf(REAL_KEY_SEPARATOR) + 1)
        : String(key || '');
      if (!navigationActive || !visibleMenuItems.value.some(item => item.key === realKey)) return;
      const intent = ++navigationIntent;
      const isCurrent = () => navigationActive && intent === navigationIntent;
      selectedKeys.value = [String(key)];
      let failure;
      let fulfilled = false;
      try {
        failure = await router.push('/' + realKey);
        fulfilled = true;
      } catch (error) {
        if (isCurrent()) message.error('页面暂时无法打开，请稍后重试。');
        throw error;
      } finally {
        if (isCurrent()) syncSelectedKeys();
        emit('navigation-settled', domEvent, fulfilled && isCurrent()
          && (!failure || isNavigationFailure(failure, NavigationFailureType.duplicated)));
      }
      // A refused/superseded leave is not a completed menu navigation. Clicking
      // the current page is different: preserve its existing Drawer-close action.
      if (isCurrent() && (!failure || isNavigationFailure(failure, NavigationFailureType.duplicated))) {
        emit('navigate');
      }
    };
    const handleLinkClick = (event) => {
      if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || event.button !== 0) event.stopPropagation();
      else event.preventDefault();
    };

    return {
      selectedKeys,
      resolvedTheme,
      visibleMenuItems,
      accountBanned,
      menuSections,
      isAdmin,
      handleSelect,
      handleLinkClick,
      MenuFoldOutlined,
      MenuUnfoldOutlined,
    };
  },
});
</script>

<style scoped>
.sider-menu-wrap {
  display: flex;
  flex-direction: column;
  min-height: calc(100dvh - var(--layout-header-height));
  padding: var(--sider-menu-padding);
  color: var(--text);
  background: var(--surface);
}
.sider-menu-wrap.is-collapsed { padding: 14px 6px; align-items: center; }
.menu-heading { min-width: 0; }
.menu-heading:not(:empty) { padding: 0 10px 18px; }
.menu-title { font-size: 16px; font-weight: 650; letter-spacing: .015em; }
.menu-subtitle { margin-top: 4px; font-size: 12px; line-height: 1.65; color: var(--text-muted); }
.collapse-button {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--control-icon-label-gap);
  width: 100%;
  min-height: var(--control-touch-min);
  height: auto;
  margin-top: var(--g-auto);
  padding: 8px 4px;
  color: var(--text-muted);
  background: var(--surface-subtle);
  border-radius: var(--radius-control);
  flex-shrink: 0;
  line-height: 1.4;
  white-space: normal;
}
.collapse-button.is-collapsed { flex-direction: column; padding: 8px 0; font-size: 12px; }
.collapse-button-icon { font-size: 16px; }
.collapse-button-label { min-width: 0; }
.collapse-button:hover, .collapse-button:focus-visible { color: var(--text); background: var(--selected); }
.collapse-button :deep(.anticon) { color: inherit; }
.menu.ant-menu {
  flex: 1;
  min-height: 0;
  margin-bottom: 14px;
  overflow-y: auto;
  border-inline-end: none;
  background: transparent;
  color: var(--text);
}
.menu.ant-menu :deep(.ant-menu-item) {
  min-height: 44px;
  height: auto;
  line-height: 1.5;
  width: 100%;
  margin: 2px 0;
  padding-block: 10px;
  border-radius: 9px;
  color: var(--text-muted);
}
.menu.ant-menu :deep(.ant-menu-item-icon) { font-size: 17px; }
.menu.ant-menu :deep(.ant-menu-title-content) { white-space: normal; }
.menu.ant-menu :deep(.ant-menu-item:not(.ant-menu-item-selected):hover) {
  background: var(--hover);
  color: var(--text);
}
.menu.ant-menu :deep(.ant-menu-item.ant-menu-item-selected) {
  color: var(--on-primary);
  background: var(--primary);
  font-weight: 600;
}
.menu.ant-menu :deep(.ant-menu-item .navigation-link) { color: inherit; text-decoration: none; }
.menu :deep(.ant-menu-item-group-title) {
  padding: 6px 12px;
  font-size: 12px;
  font-weight: 500;
  line-height: 1.5;
  letter-spacing: .05em;
  color: var(--text-muted);
  white-space: normal;
}
.menu :deep(.ant-menu-item-group:not(:first-child) .ant-menu-item-group-title) {
  margin-top: 14px;
  border-top: 1px solid var(--border);
  padding-top: 16px;
}
.menu.ant-menu-inline-collapsed { width: 60px; }
.menu.ant-menu-inline-collapsed :deep(.ant-menu-item) { display: flex; justify-content: center; align-items: center; padding-inline: 0; }
/* Keep the real link reachable by keyboard. Ant's group rules set display on
   this span, so remove it from flex sizing instead of relying on display. */
.menu.ant-menu-inline-collapsed :deep(.ant-menu-title-content) {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}
.menu.ant-menu-inline-collapsed :deep(.ant-menu-item-group-title) { display: none; }
.menu.ant-menu-inline-collapsed :deep(.ant-menu-item-group:not(:first-child)) { border-top: 1px solid var(--border); margin-top: 8px; padding-top: 8px; }
.sider-menu-wrap.is-mobile { min-height: 0; padding-top: 18px; }
.menu :deep(.ant-menu-item:focus-visible), .menu :deep(.ant-menu-item:has(a:focus-visible)) {
  outline: var(--focus-outline-width) solid currentColor;
  outline-offset: -3px;
}
@media (prefers-reduced-motion: reduce) { .sider-menu-wrap :deep(*) { transition-duration: 1ms !important; } }
</style>
