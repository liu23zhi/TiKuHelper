const test = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { createApp, h } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const { registerPublicUI, installConsoleUIGuard } = require('../../src/publicUI.js')

test('the production console loader lazily imports and registers the real widgets', async t => {
  const page = { render: () => h('div') }
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/login', name: 'loginlayout', component: page },
    { path: '/console', name: 'console', component: page },
  ] })
  t.after(() => router.options.history.destroy())
  const app = registerPublicUI(createApp(page))
  const consoleEntry = require.resolve('../../src/registerUI.js')
  installConsoleUIGuard(app, router)
  await router.push('/login')
  assert.equal(require.cache[consoleEntry], undefined)
  assert.equal(app.component('ATable'), undefined)
  await router.push('/console')
  assert.ok(require.cache[consoleEntry])
  assert.ok(app.component('ATable')); assert.ok(app.component('ConsoleTableShell'))
})

test('public routes have auth controls without loading tables, and a direct console visit waits for the real widgets', async () => {
  const page = { render: () => h('div') }
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', name: 'loginlayout', component: page, children: [{ path: 'login', name: 'login', component: page }] },
    { path: '/console', name: 'console', component: page },
    { path: '/another', name: 'another', component: page },
  ] })
  const app = registerPublicUI(createApp(page))
  let loads = 0
  installConsoleUIGuard(app, router, async () => {
    loads++
    const { registerConsoleExtras } = require('../../src/registerUI.js')
    return { registerConsoleExtras }
  })
  await router.push('/login')
  assert.ok(app.component('AForm')); assert.ok(app.component('ARadioGroup'))
  assert.equal(loads, 0); assert.equal(app.component('ATable'), undefined)
  await router.push('/console')
  assert.ok(app.component('ATable')); assert.ok(app.component('ConsoleTableShell'))
  assert.equal(loads, 1)
  await router.push('/another')
  assert.equal(loads, 1, 'install the admin widgets once for the app lifetime')
  router.options.history.destroy()
})
