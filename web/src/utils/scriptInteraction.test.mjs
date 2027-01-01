import test from 'node:test'
import assert from 'node:assert/strict'
import {
  buildScriptDebugParameters,
  buildScriptInteractionParameters,
  normalizeInteractionShortcut,
  scriptInteractionFromParameters,
  validateScriptInteraction,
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

test('managed scripts enable deep thinking unless it is explicitly disabled', () => {
  // 老脚本参数里没有这个键：必须按开启处理，否则托管脚本永远走普通搜题。
  const absent = scriptInteractionFromParameters({})
  assert.equal(absent.deepThinking, true)
  assert.equal(buildScriptInteractionParameters({}, absent)['cx.new.study.deepThinking'], true)

  // 显式关闭要能保住，且写入的是客户端真正读取的键。
  const off = buildScriptInteractionParameters({}, { ...absent, deepThinking: false })
  assert.equal(off['cx.new.study.deepThinking'], false)
  assert.equal(scriptInteractionFromParameters(off).deepThinking, false)

  // 其它参数照旧保留，不被深度思考开关影响。
  const kept = buildScriptInteractionParameters({ 'common.settings.windows-panel-width': 560 }, absent)
  assert.equal(kept['common.settings.windows-panel-width'], 560)
  assert.equal(kept['cx.new.study.deepThinking'], true)
})

test('exam-client exit and reserved shortcuts are rejected for answer, panel and exit bindings', () => {
  for (const value of [
    'Ctrl+Shift+Q', 'ctrl+shift+q', 'Ctrl+Alt+Shift+Q', 'Ctrl+Q', 'Ctrl+W',
    'Ctrl+F4', 'F5', 'Ctrl+R', 'Ctrl+Shift+R', 'F11', 'Shift+F11', 'F12',
    'Ctrl+Shift+I', 'Ctrl+Shift+J', 'Alt+ArrowLeft', 'Alt+ArrowRight',
  ]) {
    assert.equal(normalizeInteractionShortcut(value), '', `${value} must be rejected case-insensitively`)
  }
  assert.equal(normalizeInteractionShortcut('Ctrl+Shift+A'), 'Ctrl+Shift+A')
  assert.equal(normalizeInteractionShortcut('Shift+Q'), 'Shift+Q')
  assert.equal(normalizeInteractionShortcut('F9'), 'F9')
  assert.equal(normalizeInteractionShortcut('Alt+ArrowUp'), 'Alt+ArrowUp')

  const base = { answerMode: 'auto', answerKey: '', exitKey: '', panelMode: 'never', panelKey: '', manualAnswerCount: 1, deepThinking: true }
  for (const [field, patch, label] of [
    ['answerKey', { answerMode: 'manual', answerKey: 'Ctrl+Shift+Q' }, '答题按键'],
    ['exitKey', { exitKey: 'Ctrl+Shift+Q' }, '自毁按键'],
    ['panelKey', { panelMode: 'hold', panelKey: 'Ctrl+Shift+Q' }, '显示面板按键'],
    ['panelKey', { panelMode: 'hold', panelKey: 'F11' }, '显示面板按键'],
  ]) {
    const message = validateScriptInteraction({ ...base, ...patch })
    assert.match(message, new RegExp(label))
    assert.match(message, /换一个组合/)
    assert.equal(normalizeInteractionShortcut(patch[field]), '')
  }
  assert.equal(validateScriptInteraction({ ...base, panelMode: 'hold', panelKey: 'Ctrl+Shift+A' }), '')
})

test('current schema always records the exit shortcut, including an explicit empty value', () => {
  const fields = { answerMode: 'auto', answerKey: '', exitKey: '', panelMode: 'never', panelKey: '', manualAnswerCount: 1, deepThinking: true }
  const cleared = buildScriptInteractionParameters({
    'script.ui.exitShortcut': 'F8',
    selfDestructKeys: ['Ctrl+Alt+Shift+E', 'F8'],
    'destroy-key': 'F9',
    'common.settings.windows-panel-width': 560,
  }, fields)
  assert.equal(Object.hasOwn(cleared, 'script.ui.exitShortcut'), true)
  assert.equal(cleared['script.ui.exitShortcut'], '')
  assert.equal(Object.hasOwn(cleared, 'selfDestructKeys'), false)
  assert.equal(Object.hasOwn(cleared, 'destroy-key'), false)
  assert.equal(cleared['common.settings.windows-panel-width'], 560)

  const custom = buildScriptInteractionParameters({}, { ...fields, exitKey: 'alt+ctrl+x' })
  assert.equal(custom['script.ui.exitShortcut'], 'Ctrl+Alt+X')
  assert.equal(Object.hasOwn(custom, 'selfDestructKeys'), false)
})
