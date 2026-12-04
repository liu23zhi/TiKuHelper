import test from 'node:test'
import assert from 'node:assert/strict'
import {
  buildScriptDebugParameters,
  buildScriptInteractionParameters,
  scriptInteractionFromParameters,
} from './scriptInteraction.mjs'

test('script debug mode is an optional boolean parameter and preserves other settings', () => {
  const original = { 'common.settings.windows-answer-mode': 'manual', custom: 4 }
  assert.deepEqual(buildScriptDebugParameters(original, true), {
    ...original,
    'script.ui.debugMode': true,
  })
  assert.deepEqual(buildScriptDebugParameters({ ...original, 'script.ui.debugMode': true }, false), original)
  assert.deepEqual(buildScriptDebugParameters(original, false), original)
})

test('panel visibility parameter follows the display mode', () => {
  const base = { answerMode: 'auto', answerKey: '', exitKey: '', panelMode: 'never', panelKey: '' }
  const never = buildScriptInteractionParameters({}, base)
  assert.equal(never['common.settings.windows-panel-enabled'], false,
    'never 不挂面板，客户端也就没有可显示的壳')
  for (const panelMode of ['hold', 'always']) {
    const parameters = buildScriptInteractionParameters({}, { ...base, panelMode })
    assert.equal(parameters['common.settings.windows-panel-enabled'], true,
      `${panelMode} 必须挂上面板：hold 只是默认隐藏，由显示面板按键控制可见性`)
    assert.equal(parameters['script.ui.panelMode'], panelMode)
  }
})

test('hold panel mode round-trips the panel shortcut', () => {
  const parameters = buildScriptInteractionParameters({}, {
    answerMode: 'manual',
    answerKey: 'Ctrl+Alt+K',
    exitKey: 'F8',
    panelMode: 'hold',
    panelKey: 'F9',
  })
  assert.equal(parameters['script.ui.panelMode'], 'hold')
  assert.equal(parameters['script.ui.panelShortcut'], 'F9')
  assert.equal(scriptInteractionFromParameters(parameters).panelMode, 'hold')
  assert.equal(scriptInteractionFromParameters(parameters).panelKey, 'F9')
})
