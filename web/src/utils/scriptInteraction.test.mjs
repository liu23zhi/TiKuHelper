import test from 'node:test'
import assert from 'node:assert/strict'
import { buildScriptDebugParameters } from './scriptInteraction.mjs'

test('script debug mode is an optional boolean parameter and preserves other settings', () => {
  const original = { 'common.settings.windows-answer-mode': 'manual', custom: 4 }
  assert.deepEqual(buildScriptDebugParameters(original, true), {
    ...original,
    'script.ui.debugMode': true,
  })
  assert.deepEqual(buildScriptDebugParameters({ ...original, 'script.ui.debugMode': true }, false), original)
  assert.deepEqual(buildScriptDebugParameters(original, false), original)
})
