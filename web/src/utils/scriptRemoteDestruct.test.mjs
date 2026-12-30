import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const testDir = dirname(fileURLToPath(import.meta.url))
const read = (relative) => readFile(resolve(testDir, '..', relative), 'utf8')

// 远程自毁（2026-12-06 用户需求）钉子。
//
// 用户原话拆成三件事，这里逐一钉住接线层：
//  1. 「销毁使用该脚本url激活的客户端」按钮出现在两个入口共用的
//     ScriptManagement 页的操作列 —— 漏掉任何一个入口（我的脚本 / 脚本管理）
//     都等于功能对那类用户不存在；
//  2. 「一键销毁所有客户端」的范围按入口视图区分：我的脚本=account，
//     脚本管理=all —— 范围搞反就是把管理员操作弹给普通用户（或反之）；
//  3. API 层的两个端点形状稳定：单脚本带 :id，一键必须显式 scope，
//     非法 scope 在抛 TypeError —— 缺省值绝不偷偷变成「全站」。
test('both script pages expose per-row client destruction', async () => {
  const page = await read('pages/ScriptManagement/index.vue')
  // 操作列的行内销毁按钮 + 确认弹层（自毁是删除别人机器上痕迹的操作，必须确认）。
  assert.match(page, /data-script-destroy-row/)
  assert.match(page, /handleDestroyClients/)
  assert.match(page, /向使用该脚本激活的在线客户端发出自毁指令/)
  assert.match(page, /客户端只接受激活时绑定的源/)
  assert.match(page, /dismissRevokeNotice/)
  assert.match(page, /filterDismissedScriptNotices/)
  // 一键销毁按钮也在同一页：它按 isAdmin 视图切换范围与文案。
  assert.match(page, /data-script-destroy-all/)
  assert.match(page, /handleDestroyAllClients/)
  assert.match(page, /destroyAllScriptClients\(scope/)
  // 两个操作互斥使用同一个忙碌位，避免回执计数互相污染。
  assert.match(page, /const destroying = ref\(false\)/)
  assert.match(page, /submitDestroy/)
})

test('destroy API endpoints are wired with explicit scope semantics', async () => {
  const api = await read('api/TikuComponentApi.js')
  const single = api.indexOf('export function destroyScriptClients(')
  const all = api.indexOf('export function destroyAllScriptClients(')
  assert.ok(single >= 0 && all > single)
  const singleEnd = api.indexOf('\n}', single)
  const invokeSingle = new Function('request', api.slice(single, singleEnd + 2).replace('export ', '') + '; return destroyScriptClients')(config => config)
  assert.deepEqual(invokeSingle(41), {
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: '/api/scripts/41/destroy-clients',
    method: 'post',
  })
  const allEnd = api.indexOf('\n}', all)
  const invokeAll = new Function('request', api.slice(all, allEnd + 2).replace('export ', '') + '; return destroyAllScriptClients')(config => config)
  assert.deepEqual(invokeAll('account'), {
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: '/api/scripts/destroy-clients',
    method: 'post',
    data: { scope: 'account' },
  })
  assert.deepEqual(invokeAll('all').data, { scope: 'all' })
  // 非法/缺省 scope 必须在客户端就拒绝，不允许后端猜测意图。
  for (const invalid of [undefined, '', 'everyone', 'SCRIPT', ' script ']) {
    assert.throws(() => invokeAll(invalid), TypeError)
  }
})

test('revoke notice layer recognizes the remote_destruct reason', async () => {
  const notice = await read('utils/scriptRevokeNotice.mjs')
  // 前端字面量镜像里必须登记 remote_destruct，否则已知原因降级成未知 hint。
  assert.match(notice, /\['remote_destruct',/)
})

test('both views of the page describe single-client exclusivity (page identity guard)', async () => {
  const page = await read('pages/ScriptManagement/index.vue')
  assert.match(page, /默认生成随机长命令，可自行设置短命令；每条脚本同时只允许一个客户端在线。/)
})
