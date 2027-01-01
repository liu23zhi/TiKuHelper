<template>
  <nav class="sider-menu-wrap" :class="{ 'is-collapsed': collapsed, 'is-mobile': mobile }" :aria-label="isAdmin ? '管理导航' : '用户导航'">
    <div class="menu-heading">
      <div v-if="!collapsed" class="menu-title">{{ isAdmin ? '管理导航' : '用户导航' }}</div>
      <div v-if="!collapsed" class="menu-subtitle">
        {{ isAdmin ? '管理题库、AI 搜索、用户和账单' : '管理个人记录、充值、令牌和账单' }}
      </div>
      <div v-if="!collapsed && isAdmin && !accountBanned" class="menu-search-box">
        <a-input
          v-model:value="menuFilter"
          size="small"
          allow-clear
          placeholder="快速筛选菜单…"
          aria-label="快速筛选管理导航菜单"
          class="menu-search-input"
        >
          <template #prefix>
            <SearchOutlined aria-hidden="true" />
          </template>
        </a-input>
      </div>
    </div>
    <a-menu
      :key="accountBanned ? 'appeal' : isAdmin ? 'admin' : 'user'"
      :id="navigationId"
      mode="inline"
      :inline-indent="16"
      :theme="resolvedTheme"
      :inline-collapsed="collapsed"
      :force-sub-menu-render="true"
      v-model:selectedKeys="selectedKeys"
      :open-keys="effectiveOpenKeys"
      @open-change="handleOpenChange"
      @click="handleSelect"
      class="menu"
    >
      <template v-for="section in filteredMenuSections" :key="section.key">
        <!-- 管理员：普通用户可见（置顶默认折叠组）；仅管理员可见（7 个可折叠业务域）。 -->
        <a-sub-menu
          v-if="section.collapsible && section.title"
          :key="'section:' + section.key"
          :data-menu-section="section.key"
          class="menu-shared-submenu"
        >
          <template #icon>
            <UserOutlined />
          </template>
          <template #title>
            <span v-if="collapsed || menuFilter.trim()" class="menu-section-title">{{ section.title }}</span>
            <button v-else type="button" class="menu-toggle menu-section-title"
                    :aria-expanded="isSubmenuOpen('section:' + section.key)">{{ section.title }}</button>
          </template>
          <a-menu-item
            v-for="item in section.items"
            :key="section.key + ':' + item.key"
            :data-menu-key="item.key"
            :aria-hidden="!isSubmenuOpen('section:' + section.key) ? 'true' : undefined"
          >
            <template #icon>
              <component :is="item.icon" />
            </template>
            <span class="menu-label"><a class="navigation-link" :href="'/' + item.key" :tabindex="!isSubmenuOpen('section:' + section.key) ? -1 : undefined" @click="handleLinkClick">{{ item.label }}</a></span>
          </a-menu-item>
        </a-sub-menu>

        <a-menu-item-group v-else-if="section.title" :data-menu-section="section.key">
          <template #title>
            <span class="menu-section-title">{{ section.title }}</span>
          </template>
          <template v-if="section.groups && section.groups.length">
            <a-sub-menu
              v-for="group in section.groups"
              :key="'group:' + group.key"
              :data-menu-group="group.key"
            >
              <template #icon>
                <component :is="group.icon" />
              </template>
              <template #title>
                <span v-if="collapsed || menuFilter.trim()" class="menu-group-title">{{ group.title }}</span>
                <button v-else type="button" class="menu-toggle menu-group-title"
                        :aria-expanded="isSubmenuOpen('group:' + group.key)">{{ group.title }}</button>
              </template>
              <a-menu-item
                v-for="item in group.items"
                :key="section.key + ':' + item.key"
                :data-menu-key="item.key"
                :aria-hidden="!isSubmenuOpen('group:' + group.key) ? 'true' : undefined"
              >
                <template #icon>
                  <component :is="item.icon" />
                </template>
                <span class="menu-label"><a class="navigation-link" :href="'/' + item.key" :tabindex="!isSubmenuOpen('group:' + group.key) ? -1 : undefined" @click="handleLinkClick">{{ item.label }}</a></span>
              </a-menu-item>
            </a-sub-menu>
          </template>
          <template v-else>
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
          </template>
        </a-menu-item-group>

        <!-- 普通用户与申诉模式：无标题扁平列表。 -->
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
    <p v-if="!collapsed && isAdmin && menuFilter.trim() && !hasFilteredResults" class="menu-search-empty" role="status">
      未找到匹配“{{ menuFilter.trim() }}”的菜单项
    </p>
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
  TrophyOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  KeyOutlined,
  CloudServerOutlined,
} from '@ant-design/icons-vue';
// 单独一行引入（不并入上面那个 import 块）：serviceStatusPageSource.test.mjs 用
// /CloudServerOutlined,?\s*\n\} from '@ant-design\/icons-vue'/ 钉住「服务器状态」图标
// 必须紧邻 import 块末尾，往那块里插任何新图标都会让那条断言假红。
// 这不是绕过检查 —— 那条断言的语义是「CloudServerOutlined 确实被引入」，单独 import 同样满足。
import {
  LaptopOutlined,
  SearchOutlined,
  BookOutlined,
  CustomerServiceOutlined,
  SafetyOutlined,
  AlertOutlined,
  PictureOutlined,
  FileProtectOutlined,
  BugOutlined,
  ScanOutlined,
  HddOutlined,
  AuditOutlined,
  ControlOutlined,
  LinkOutlined,
  CloudDownloadOutlined,
  FileSearchOutlined,
} from '@ant-design/icons-vue';
import { isAdminUser } from '../../utils/currentUser';
import { buildTablePreferenceScope } from '../../composables/useTablePreferences.mjs';
import { useReviewRebateAvailability } from '../../utils/reviewRebateAvailability';
import { THEME_CONTROLLER_KEY } from '../../utils/themeMode.mjs';
import { isChunkLoadError } from '../../utils/chunkLoadRecovery';

const SIDEBAR_OPEN_KEYS_PREFIX = 'tikuhelper:sidebar-open:v1:';
const DEFAULT_ADMIN_OPEN_GROUPS = ['group:tiku', 'group:users'];

const ADMIN_MENU_ITEMS = [
  // ── 共享区（普通用户可见，文案由 USER_MENU_ITEMS 派生）──
  { key: 'profile', label: '个人中心', icon: UserOutlined },
  { key: 'my-devices', label: '我的设备', icon: LaptopOutlined },
  { key: 'user-usage', label: '个人使用', icon: CreditCardOutlined },
  { key: 'my-tokens', label: '我的令牌', icon: SafetyCertificateOutlined },
  { key: 'scripts', label: '我的脚本', icon: CodeOutlined },
  { key: 'my-referral', label: '我的邀请', icon: ShareAltOutlined },
  { key: 'review-rebate', label: '评价返现', icon: StarOutlined },
  { key: 'tickets', label: '工单反馈', icon: FileTextOutlined },
  { key: 'service-status', label: '服务器状态', icon: CloudServerOutlined },

  // ── 仅管理员可见：1. 题库与检索（4 项）──
  { key: 'component', label: '题库总览', icon: BookOutlined, group: 'tiku' },
  { key: 'import', label: '智能导入', icon: DownloadOutlined, group: 'tiku' },
  { key: 'search-account-config', label: '渠道与默认账号', icon: SettingOutlined, group: 'tiku' },
  { key: 'ai-search-config', label: 'AI 搜索配置', icon: RobotOutlined, group: 'tiku' },

  // ── 仅管理员可见：2. 用户与工单（6 项）──
  { key: 'userlist', label: '用户管理', icon: TeamOutlined, group: 'users' },
  { key: 'ticket-admin', label: '工单管理', icon: CustomerServiceOutlined, group: 'users' },
  { key: 'user-portrait', label: '用户画像', icon: PieChartOutlined, group: 'users' },
  { key: 'archived-users', label: '已归档账号', icon: InboxOutlined, group: 'users' },
  { key: 'binding-history', label: '账号绑定历史', icon: LinkOutlined, group: 'users' },
  { key: 'token-admin', label: '令牌管理', icon: SafetyCertificateOutlined, group: 'users' },

  // ── 仅管理员可见：3. 财务与营销（5 项）──
  { key: 'billing-admin', label: '账单明细', icon: AccountBookOutlined, group: 'finance' },
  { key: 'recharge-orders', label: '充值记录', icon: CreditCardOutlined, group: 'finance' },
  { key: 'user-levels', label: '等级与充值阶梯', icon: TrophyOutlined, group: 'finance' },
  { key: 'referral-rebates', label: '邀请与赠送管理', icon: GiftOutlined, group: 'finance' },
  { key: 'review-rebate-admin', label: '评价返现管理', icon: StarOutlined, group: 'finance' },

  // ── 仅管理员可见：4. 风控与内容安全（7 项）──
  { key: 'risk-admin', label: '风控管理', icon: AlertOutlined, group: 'risk' },
  { key: 'blacklist', label: '黑名单管理', icon: StopOutlined, group: 'risk' },
  { key: 'whitelist', label: '白名单管理', icon: SafetyOutlined, group: 'risk' },
  { key: 'user-bans', label: '账号封禁', icon: StopOutlined, group: 'risk' },
  { key: 'device-admin', label: '设备管理', icon: LaptopOutlined, group: 'risk' },
  { key: 'sensitive-image', label: '敏感图片检测', icon: PictureOutlined, group: 'risk' },
  { key: 'sensitive-word', label: '敏感词检测记录', icon: FileSearchOutlined, group: 'risk' },

  // ── 仅管理员可见：5. 客户端与脚本（5 项）──
  { key: 'script-admin', label: '脚本管理', icon: CodeOutlined, group: 'client' },
  { key: 'script-activation-codes', label: '脚本激活码', icon: KeyOutlined, group: 'client' },
  { key: 'extension-updates', label: '扩展更新', icon: CloudDownloadOutlined, group: 'client' },
  { key: 'extension-logs', label: '客户端诊断日志', icon: BugOutlined, group: 'client' },
  { key: 'user-exam-tool', label: '客户端数据库工具', icon: DatabaseOutlined, group: 'client' },

  // ── 仅管理员可见：6. 数据与缓存（3 项）──
  { key: 'location-hub', label: '归属地与 IP 段管理', icon: GlobalOutlined, group: 'data' },
  { key: 'ocr-cache', label: 'OCR 缓存管理', icon: ScanOutlined, group: 'data' },
  { key: 'ticket-image-cache', label: '工单图片缓存', icon: HddOutlined, group: 'data' },

  // ── 仅管理员可见：7. 系统与运维（4 项）──
  { key: 'system-settings', label: '系统设置', icon: ControlOutlined, group: 'ops' },
  { key: 'agreement-admin', label: '用户协议管理', icon: FileProtectOutlined, group: 'ops' },
  { key: 'loglist', label: '操作日志', icon: AuditOutlined, group: 'ops' },
  { key: 'service-status-admin', label: '服务器状态详情', icon: CloudServerOutlined, group: 'ops' },
]

const ADMIN_ONLY_GROUPS = [
  { key: 'tiku', title: '题库与检索', icon: BookOutlined },
  { key: 'users', title: '用户与工单', icon: TeamOutlined },
  { key: 'finance', title: '财务与营销', icon: AccountBookOutlined },
  { key: 'risk', title: '风控与内容安全', icon: SafetyOutlined },
  { key: 'client', title: '客户端与脚本', icon: CodeOutlined },
  { key: 'data', title: '数据与缓存', icon: DatabaseOutlined },
  { key: 'ops', title: '系统与运维', icon: ToolOutlined },
]

const USER_MENU_ITEMS = [
  { key: 'profile', label: '个人中心', icon: UserOutlined },
  { key: 'my-devices', label: '我的设备', icon: LaptopOutlined },
  { key: 'user-usage', label: '个人使用', icon: CreditCardOutlined },
  { key: 'my-tokens', label: '我的令牌', icon: SafetyCertificateOutlined },
  { key: 'scripts', label: '我的脚本', icon: CodeOutlined },
  { key: 'my-referral', label: '我的邀请', icon: ShareAltOutlined },
  { key: 'review-rebate', label: '评价返现', icon: StarOutlined },
  { key: 'tickets', label: '工单反馈', icon: FileTextOutlined },
  { key: 'service-status', label: '服务器状态', icon: CloudServerOutlined },
]

// 合并后的旧路由别名 → 侧边栏主入口 key（保证旧书签/直接访问时侧边栏正确高亮）。
const ROUTE_TO_MENU_KEY = {
  'wechat-bindings': 'binding-history',
  'phone-bindings': 'binding-history',
  'location-cache': 'location-hub',
  'ip-location-cache': 'location-hub',
  'ip-segments': 'location-hub',
  'phone-location-cache': 'location-hub',
  'referral-invites': 'referral-rebates',
}

// 普通用户可见组从 USER_MENU_ITEMS 派生：手抄一份清单会在新增页面时漂移，
// 所以只用 USER_MENU_ITEMS 的 key 集合做过滤，key 是唯一判据。
// >>> sidebar-section-derivation (sidebarSectionSource.test.mjs 依赖此段原文执行，改动请同步该测试)
const USER_MENU_KEYS = new Set(USER_MENU_ITEMS.map((item) => item.key))

// 分区标题（task_doc/123：普通用户可见区 / 仅管理员可见区）。
const ADMIN_SECTION_TITLES = {
  shared: '普通用户可见',
  adminOnly: '仅管理员可见',
}

const USER_MENU_BY_KEY = new Map(USER_MENU_ITEMS.map((item) => [item.key, item]))
/** sharedSectionItem 取管理端顺序 + 用户端文案，两者都不丢。 */
const sharedSectionItem = (adminItem) => {
  const userItem = USER_MENU_BY_KEY.get(adminItem.key)
  return userItem ? { ...adminItem, label: userItem.label } : adminItem
}
const adminOnlyItems = ADMIN_MENU_ITEMS.filter((item) => !USER_MENU_KEYS.has(item.key))
const ADMIN_MENU_SECTIONS = [
  {
    key: 'shared',
    title: ADMIN_SECTION_TITLES.shared,
    collapsible: true,
    items: ADMIN_MENU_ITEMS.filter((item) => USER_MENU_KEYS.has(item.key)).map(sharedSectionItem),
  },
  {
    key: 'admin-only',
    title: ADMIN_SECTION_TITLES.adminOnly,
    items: adminOnlyItems,
    groups: (typeof ADMIN_ONLY_GROUPS !== 'undefined' ? ADMIN_ONLY_GROUPS : []).map((group) => ({
      ...group,
      items: adminOnlyItems.filter((item) => item.group === group.key),
    })).filter((group) => group.items.length > 0),
  },
]

// 普通用户仍然只有一个无标题的扁平列表：不出现任何分区标题。
const USER_MENU_SECTIONS = [{ key: 'user', title: '', items: USER_MENU_ITEMS }]
// <<< sidebar-section-derivation

function readSavedOpenKeys(scope) {
  if (!scope) return null
  try {
    const raw = globalThis.localStorage?.getItem(SIDEBAR_OPEN_KEYS_PREFIX + scope)
    if (!raw) return null
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed.filter((k) => typeof k === 'string') : null
  } catch {
    return null
  }
}

function writeSavedOpenKeys(scope, keys) {
  if (!scope) return
  try {
    globalThis.localStorage?.setItem(SIDEBAR_OPEN_KEYS_PREFIX + scope, JSON.stringify(keys))
  } catch {
    // Non-sensitive UI preference; ignore quota/private-mode errors.
  }
}

export default defineComponent({
  name: 'SiderMenu',
  components: { SearchOutlined, UserOutlined },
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
    const menuFilter = ref('');
    const openKeys = ref([...DEFAULT_ADMIN_OPEN_GROUPS]);
    // Hover popups in the icon rail must not overwrite expanded sidebar preferences.
    const popupKeys = ref([]);
    watch(() => props.collapsed, () => { popupKeys.value = []; });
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
      return sections.map(section => {
        const filteredItems = section.items.filter(item => visibleKeys.has(item.key));
        const filteredGroups = Array.isArray(section.groups)
          ? section.groups
            .map(group => ({ ...group, items: group.items.filter(item => visibleKeys.has(item.key)) }))
            .filter(group => group.items.length > 0)
          : undefined;
        return { ...section, items: filteredItems, ...(filteredGroups ? { groups: filteredGroups } : {}) };
      });
    });

    const filteredMenuSections = computed(() => {
      const q = menuFilter.value.trim().toLowerCase();
      if (!q || !isAdmin.value || accountBanned.value || props.collapsed) return menuSections.value;
      const matchItem = (item) => String(item.label || '').toLowerCase().includes(q)
        || String(item.key || '').toLowerCase().includes(q);
      return menuSections.value
        .map(section => {
          const items = section.items.filter(matchItem);
          const groups = Array.isArray(section.groups)
            ? section.groups
              .map(group => ({ ...group, items: group.items.filter(matchItem) }))
              .filter(group => group.items.length > 0)
            : undefined;
          return { ...section, items, ...(groups ? { groups } : {}) };
        })
        .filter(section => section.items.length > 0);
    });

    const hasFilteredResults = computed(() => filteredMenuSections.value.some(section => section.items.length > 0));

    // 分区里 menu-item 的 key 带分区前缀，选中态要还原成真实 key。
    const REAL_KEY_SEPARATOR = ':';
    const keysOfSection = (group) => (group.items || []).map((item) => item.key);
    const selectedKeyFor = (realKey) => {
      const section = (menuSections.value || []).find((group) => keysOfSection(group).includes(realKey));
      return section?.title ? section.key + REAL_KEY_SEPARATOR + realKey : realKey;
    };

    const parentSubmenuKeyFor = (realKey) => {
      if (!isAdmin.value || accountBanned.value) return '';
      const shared = menuSections.value.find(s => s.key === 'shared');
      if (shared?.items?.some(item => item.key === realKey)) return 'section:shared';
      const adminOnly = menuSections.value.find(s => s.key === 'admin-only');
      const matchedGroup = adminOnly?.groups?.find(group => group.items.some(item => item.key === realKey));
      return matchedGroup ? 'group:' + matchedGroup.key : '';
    };

    const prefScope = computed(() => buildTablePreferenceScope(props.currentUser));
    const restoreOpenKeys = () => {
      if (!isAdmin.value || accountBanned.value) {
        openKeys.value = [];
        return;
      }
      const saved = readSavedOpenKeys(prefScope.value);
      openKeys.value = saved ? [...saved] : [...DEFAULT_ADMIN_OPEN_GROUPS];
    };

    const ensureActiveSubmenuOpen = (matchedKey) => {
      const parentKey = parentSubmenuKeyFor(matchedKey);
      if (parentKey && !openKeys.value.includes(parentKey)) {
        openKeys.value = [...openKeys.value, parentKey];
      }
    };

    const syncSelectedKeys = () => {
      const name = String(route.name || '');
      const rawKey = visibleMenuItems.value.some(item => item.key === name)
        ? name
        : (ROUTE_TO_MENU_KEY[name] || String(route.path || '').split('/').filter(Boolean).pop());
      const currentKey = ROUTE_TO_MENU_KEY[rawKey] || rawKey;
      const matched = visibleMenuItems.value.some((item) => item.key === currentKey)
        ? currentKey
        : visibleMenuItems.value[0]?.key;
      selectedKeys.value = matched ? [selectedKeyFor(matched)] : [];
      if (matched) ensureActiveSubmenuOpen(matched);
    };

    watch(
      () => [prefScope.value, isAdmin.value, accountBanned.value],
      () => {
        popupKeys.value = [];
        restoreOpenKeys();
        syncSelectedKeys();
      },
      { immediate: true }
    );

    watch(
      () => [route.path, isAdmin.value, accountBanned.value, visibleMenuItems.value.map((item) => item.key).join(',')],
      syncSelectedKeys,
      { immediate: true }
    );

    const effectiveOpenKeys = computed(() => {
      if (!isAdmin.value || accountBanned.value) return [];
      if (props.collapsed) return popupKeys.value;
      if (menuFilter.value.trim()) {
        const allMatching = [];
        for (const section of filteredMenuSections.value) {
          if (section.collapsible) allMatching.push('section:' + section.key);
          for (const group of section.groups || []) allMatching.push('group:' + group.key);
        }
        return allMatching;
      }
      return openKeys.value;
    });

    const isSubmenuOpen = (submenuKey) => effectiveOpenKeys.value.includes(submenuKey);

    const handleOpenChange = (nextKeys) => {
      const normalized = Array.isArray(nextKeys) ? nextKeys.filter(k => typeof k === 'string') : [];
      if (props.collapsed) { popupKeys.value = normalized; return; }
      if (menuFilter.value.trim()) return;
      openKeys.value = normalized;
      writeSavedOpenKeys(prefScope.value, normalized);
    };

    const handleSelect = async ({ key, domEvent }) => {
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
        if (isChunkLoadError(error)) return;
        if (isCurrent()) message.error('页面暂时无法打开，请稍后重试。');
        throw error;
      } finally {
        if (isCurrent()) syncSelectedKeys();
        emit('navigation-settled', domEvent, fulfilled && isCurrent()
          && (!failure || isNavigationFailure(failure, NavigationFailureType.duplicated)));
      }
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
      effectiveOpenKeys,
      isSubmenuOpen,
      menuFilter,
      hasFilteredResults,
      resolvedTheme,
      visibleMenuItems,
      accountBanned,
      menuSections,
      filteredMenuSections,
      isAdmin,
      handleOpenChange,
      handleSelect,
      handleLinkClick,
      MenuFoldOutlined,
      MenuUnfoldOutlined,
      UserOutlined,
      SearchOutlined,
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
.menu-heading:not(:empty) { padding: 0 10px 14px; }
.menu-title { font-size: 16px; font-weight: 650; letter-spacing: .015em; }
.menu-subtitle { margin-top: 4px; font-size: 12px; line-height: 1.65; color: var(--text-muted); }
.menu-search-box { margin-top: 10px; }
.menu-search-input { border-radius: 8px; }
.menu-search-empty {
  padding: 12px;
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
  text-align: center;
}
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
  min-height: 38px;
  height: auto;
  line-height: 1.45;
  width: 100%;
  margin: 2px 0;
  padding-block: 7px;
  border-radius: 9px;
  color: var(--text-muted);
  transition: background-color 0.16s ease, color 0.16s ease, box-shadow 0.16s ease;
}
.menu.ant-menu:not(.ant-menu-inline-collapsed) :deep(> .ant-menu-item),
.menu.ant-menu:not(.ant-menu-inline-collapsed) :deep(.ant-menu-item-group-list > .ant-menu-item) {
  padding-inline: 12px !important;
}
.menu.ant-menu :deep(.ant-menu-submenu-title) {
  min-height: 40px;
  height: auto;
  line-height: 1.45;
  width: 100%;
  margin: 2px 0;
  border-radius: 10px;
  font-weight: 550;
  color: var(--text);
  transition: background-color 0.16s ease, color 0.16s ease;
}
.menu.ant-menu:not(.ant-menu-inline-collapsed) :deep(.ant-menu-submenu-title) {
  padding-inline: 12px 30px !important;
}
.menu.ant-menu :deep(.ant-menu-submenu-title:hover) {
  background: var(--hover);
  color: var(--text);
}
.menu.ant-menu :deep(.ant-menu-submenu-open > .ant-menu-submenu-title) {
  font-weight: 600;
  color: var(--text);
}
.menu.ant-menu :deep(.ant-menu-submenu-arrow) {
  inset-inline-end: 12px;
  color: var(--text-muted);
}
/* Collapsible group tray: rounded recessed surface instead of Ant's flat square block. */
.menu.ant-menu:not(.ant-menu-inline-collapsed) :deep(.ant-menu-sub.ant-menu-inline) {
  margin: 4px 0 8px;
  padding: 5px 6px;
  border-radius: 12px;
  background: var(--surface-subtle);
  border: 1px solid color-mix(in srgb, var(--border) 72%, transparent);
  overflow: hidden;
}
.menu.ant-menu:not(.ant-menu-inline-collapsed) :deep(.ant-menu-sub.ant-menu-inline .ant-menu-item) {
  min-height: 36px;
  margin: 2px 0;
  padding-block: 6px;
  padding-inline: 14px 10px !important;
  border-radius: 8px;
}
.menu.ant-menu:not(.ant-menu-inline-collapsed) :deep(.ant-menu-sub.ant-menu-inline .ant-menu-item:not(.ant-menu-item-selected):hover) {
  background: var(--surface);
  color: var(--text);
  box-shadow: var(--shadow-1);
}
.menu.ant-menu :deep(.ant-menu-item-icon) { font-size: 16px; flex-shrink: 0; }
.menu.ant-menu :deep(.ant-menu-title-content) {
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.menu.ant-menu :deep(.ant-menu-item:not(.ant-menu-item-selected):hover) {
  background: var(--hover);
  color: var(--text);
}
.menu.ant-menu :deep(.ant-menu-item.ant-menu-item-selected) {
  color: var(--on-primary);
  background: var(--primary);
  font-weight: 600;
}
.menu.ant-menu :deep(.ant-menu-item .navigation-link) { color: inherit; text-decoration: none; white-space: nowrap; }
.menu-group-title, .menu-section-title, .menu-label { white-space: nowrap; }
.menu-toggle { border: 0; padding: 0; background: transparent; font: inherit; color: inherit; cursor: pointer; }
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
  margin-top: 10px;
  border-top: 1px solid var(--border);
  padding-top: 12px;
}
.menu.ant-menu-inline-collapsed { width: 60px; }
.menu.ant-menu-inline-collapsed :deep(.ant-menu-item),
.menu.ant-menu-inline-collapsed :deep(.ant-menu-submenu-title) {
  display: flex;
  justify-content: center;
  align-items: center;
  padding-inline: 0;
}
.menu.ant-menu-inline-collapsed :deep(.ant-menu-submenu-selected > .ant-menu-submenu-title) {
  background: var(--primary);
  color: var(--on-primary);
}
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
.menu :deep(.ant-menu-item:focus-visible), .menu :deep(.ant-menu-item:has(a:focus-visible)),
.menu :deep(.ant-menu-submenu-title:has(.menu-toggle:focus-visible)) {
  outline: var(--focus-outline-width) solid currentColor;
  outline-offset: -3px;
}
/* The title's outline replaces the clipped ring inside Ant's ellipsis wrapper. */
.menu :deep(.ant-menu-submenu-title:has(.menu-toggle:focus-visible) .menu-toggle) { outline: none; }
@media (prefers-reduced-motion: reduce) { .sider-menu-wrap :deep(*) { transition-duration: 1ms !important; } }
</style>
