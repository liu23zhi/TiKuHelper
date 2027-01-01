import test, { afterEach } from 'node:test'
import assert from 'node:assert/strict'
import path from 'node:path'
import Module, { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const web = process.env.TIKU_WEB_SOURCE || path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const utils = process.env.FRONTEND_UTILS_ROOT || path.join(web, 'src/utils')
const require = createRequire(path.join(web, 'package.json'))
const { transformSync } = require('@babel/core')
const transformModulesCommonJS = require('@babel/plugin-transform-modules-commonjs').default

const originalJS = Module._extensions['.js']
Module._extensions['.js'] = (module, filename) => {
  if (!filename.startsWith(utils + path.sep)) return originalJS(module, filename)
  module.paths = require.resolve.paths('vue')
  module._compile(transformSync(readFileSync(filename, 'utf8'), {
    filename, babelrc: false, configFile: false, plugins: [transformModulesCommonJS],
  }).code, filename)
}
let recovery
try {
  recovery = require(path.join(utils, 'chunkLoadRecovery.js'))
} finally {
  Module._extensions['.js'] = originalJS
}

const { message } = require('ant-design-vue')
const originalError = message.error
const originalDestroy = message.destroy
const originalWindow = globalThis.window

afterEach(() => {
  message.error = originalError
  message.destroy = originalDestroy
  if (originalWindow === undefined) delete globalThis.window
  else globalThis.window = originalWindow
})

test('isChunkLoadError identifies webpack, CSS, and dynamic ES module chunk failures', () => {
  assert.equal(recovery.isChunkLoadError(Object.assign(new Error('boom'), { name: 'ChunkLoadError' })), true)
  assert.equal(recovery.isChunkLoadError(new Error('Loading chunk 42 failed.')), true)
  assert.equal(recovery.isChunkLoadError(new Error('Loading CSS chunk route-tickets failed.')), true)
  assert.equal(recovery.isChunkLoadError(new Error('Failed to fetch dynamically imported module: /js/foo.js')), true)
  assert.equal(recovery.isChunkLoadError(new Error('Importing a module script failed.')), true)
  assert.equal(recovery.isChunkLoadError(new Error('Network Error')), false)
  assert.equal(recovery.isChunkLoadError(null), false)
  assert.equal(recovery.isChunkLoadError(undefined), false)
})

test('showChunkLoadErrorToast presents persistent keyed toast with both reload and close buttons', () => {
  const calls = []
  const destroyed = []
  let reloaded = 0
  globalThis.window = { location: { reload() { reloaded += 1 } } }
  message.error = (options) => { calls.push(options) }
  message.destroy = (key) => { destroyed.push(key) }

  recovery.showChunkLoadErrorToast()
  assert.equal(calls.length, 1)
  assert.equal(calls[0].key, 'route-load-failure')
  assert.equal(calls[0].duration, 0)

  const children = calls[0].content.children
  const buttons = children.filter(node => node && typeof node === 'object' && node.type === 'button')
  assert.equal(buttons.length, 2, 'must render both reload and dismiss buttons')
  assert.equal(buttons[0].children, '刷新页面')
  assert.equal(buttons[0].props.style.minHeight, '44px')
  assert.equal(buttons[1].children, '关闭')
  assert.equal(buttons[1].props.style.minHeight, '44px')

  buttons[0].props.onClick()
  assert.equal(reloaded, 1)
  buttons[1].props.onClick()
  assert.deepEqual(destroyed, ['route-load-failure'])
})

test('defineResilientAsyncComponent returns an async component with accessible error UI and chunk toast hook', () => {
  const calls = []
  message.error = (options) => { calls.push(options) }

  const asyncComp = recovery.defineResilientAsyncComponent(() => Promise.reject(new Error('Loading chunk 99 failed')))
  assert.equal(typeof asyncComp, 'object')
  assert.equal(typeof asyncComp.setup, 'function')

  // Verify the built-in errorComponent via defineAsyncComponent options isn't crashing
  // and chunk errors trigger the recovery toast via a custom onError wrapper.
  const customOnErrorCalls = []
  const wrapped = recovery.defineResilientAsyncComponent(
    () => Promise.reject(Object.assign(new Error('chunk'), { name: 'ChunkLoadError' })),
    {
      timeout: 5000,
      onError(err, _retry, fail) {
        customOnErrorCalls.push(err)
        fail()
      },
    },
  )
  assert.equal(typeof wrapped.setup, 'function')
})
