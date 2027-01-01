import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';

const testDir = dirname(fileURLToPath(import.meta.url));
const layoutPath = resolve(testDir, '../layout/TikuAdapterLayout.vue');
const menuPath = resolve(testDir, '../components/SiderMenu/index.vue');

test('sidebar provides an accessible collapse toggle wired to the layout', async () => {
  const [layout, menu] = await Promise.all([
    readFile(layoutPath, 'utf8'),
    readFile(menuPath, 'utf8'),
  ]);

  assert.match(layout, /siderCollapsed/);
  assert.match(layout, /@toggle="toggleSider"/);
  assert.match(menu, /aria-expanded/);
  assert.match(menu, /:aria-controls="navigationId"/);
  assert.match(menu, /navigationId: \{ type: String, default: 'portal-navigation' \}/);
  assert.match(menu, /折叠侧边栏/);
  assert.match(menu, /展开侧边栏/);
  assert.match(menu, /margin-top:\s*var\(--g-auto\)/);
});

test('sidebar collapse toggle shows an icon like the menu items do', async () => {
  const menu = await readFile(menuPath, 'utf8');

  // 与菜单项一致：从同一图标包引入折叠/展开图标。
  assert.match(menu, /MenuFoldOutlined/);
  assert.match(menu, /MenuUnfoldOutlined/);
  assert.match(menu, /from '@ant-design\/icons-vue'/);

  // 图标必须真正渲染进按钮：折叠时用展开图标，展开时用折叠图标。
  assert.match(menu, /:is="collapsed \? MenuUnfoldOutlined : MenuFoldOutlined"/);
  assert.match(menu, /class="collapse-button-icon"/);

  // Mobile navigation is an expanded drawer; desktop collapse remains icon-only.
  assert.match(menu, /v-if="!collapsed" class="collapse-button-label">折叠侧边栏<\/span>/);
  assert.match(layoutPath, /TikuAdapterLayout\.vue$/);
  assert.match(menu, /v-if="showCollapse"/);
  assert.match(menu, /:title="collapsed \? '展开侧边栏' : '折叠侧边栏'"/);

  // setup() 必须把图标暴露给模板，否则 _ctx 解析不到。
  assert.match(menu, /return \{[\s\S]*MenuFoldOutlined,[\s\S]*MenuUnfoldOutlined,[\s\S]*\}/);

  // 折叠态样式：图标居中。
  assert.match(menu, /\.collapse-button\.is-collapsed/);
  assert.match(menu, /\.collapse-button-icon\s*\{[^}]*font-size/);
});

test('sidebar width prevents label wrapping and drawers/submenu trays use rounded surfaces', async () => {
  const [tokens, consoleCss, menu] = await Promise.all([
    readFile(resolve(testDir, '../styles/theme-tokens.css'), 'utf8'),
    readFile(resolve(testDir, '../styles/console.css'), 'utf8'),
    readFile(menuPath, 'utf8'),
  ]);

  const widthMatch = tokens.match(/--layout-sider-width:\s*(\d+)px/);
  assert.ok(widthMatch && Number(widthMatch[1]) >= 260, `expected --layout-sider-width >= 260px, got ${widthMatch?.[0]}`);
  assert.match(menu, /:inline-indent="16"/);
  assert.match(menu, /\.ant-menu-sub\.ant-menu-inline\)\s*\{[^}]*border-radius:\s*12px/s);
  assert.match(menu, /\.ant-menu-title-content\)\s*\{[^}]*white-space:\s*nowrap/s);
  assert.match(consoleCss, /\.ant-drawer-right\s+\.ant-drawer-content-wrapper\s*\{[^}]*border-radius:\s*16px 0 0 16px/s);
  assert.match(consoleCss, /\.ant-drawer-left\s+\.ant-drawer-content-wrapper\s*\{[^}]*border-radius:\s*0 16px 16px 0/s);
});
