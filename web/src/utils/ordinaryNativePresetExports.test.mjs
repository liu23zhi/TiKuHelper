import assert from 'node:assert/strict'
import test from 'node:test'
import { buildOrdinaryNativeOutputs } from '../pages/ScriptManagement/ordinaryNativePresetExports.mjs'

const base = { nativePath: '', dataDir: '.data', enabled: true, collapsed: true, top: 16, right: 16, width: 460, theme: 'pink' }

test('explicit ordinary browser preferences generate JSON without a local EXE and do not generate an incomplete CLI', () => {
  const advanced = { 'common.settings.extension-enabled': false, 'common.settings.windows-answer-threads': 1 }
  const result = buildOrdinaryNativeOutputs({ ...base, advanced })
  assert.equal(result.cli, '')
  assert.equal(result.jsonOnly, true)
  for (const [key, value] of Object.entries(advanced)) assert.equal(JSON.parse(result.json).settings[key], value)
  assert.doesNotMatch(result.json, /nativePath|api.?key|noDiskWrite/i)
  for (const invalid of [{ 'common.settings.windows-answer-threads': '1' }, { 'cx.new.study.enableExamAutoSubmit': true }]) {
    assert.throws(() => buildOrdinaryNativeOutputs({ ...base, advanced: invalid }), /普通会话设置无效/)
  }
})
