import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { readAdminBindingHistory } from './bindingHistoryHelpers.mjs'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

test('nested admin binding response is recognized as successful history', () => {
  const rows = [{ id: 7, state: 'active', valueMasked: '138****0000' }]
  assert.deepEqual(readAdminBindingHistory({ status: 200, data: { bindings: { items: rows } } }), { ok: true, rows })
})

test('a successful empty response is distinct from a failed request', () => {
  assert.deepEqual(readAdminBindingHistory({ status: 200, data: { bindings: { items: [] } } }), { ok: true, rows: [] })
  assert.deepEqual(readAdminBindingHistory({ status: 503, data: { bindings: { items: [] } } }), { ok: false, rows: [] })
  assert.deepEqual(readAdminBindingHistory({ status: 200, data: { bindings: {} } }), { ok: false, rows: [] })
})

test('BindingHistory summary cards do not force active/voided counts to 0 when state filter is applied', async () => {
  const content = await readFile(path.join(__dirname, '..', 'pages', 'BindingHistory', 'index.vue'), 'utf8')
  assert.match(content, /activeFilterState === 'active'[\s\S]*stateCount\.active = total\.value[\s\S]*stateCount\.voided = null/)
  assert.match(content, /activeFilterState === 'voided'[\s\S]*stateCount\.active = null[\s\S]*stateCount\.voided = total\.value/)
  assert.match(content, /stateCount\.active !== null/)
  assert.match(content, /stateCount\.voided !== null/)
})
