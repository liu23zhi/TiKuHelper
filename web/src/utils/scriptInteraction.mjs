const prefix = 'common.settings.windows-'
// Canonical snapshot contract written together with the form. The server uses
// it to distinguish an explicit empty exit shortcut from a legacy snapshot
// that never stored the field and therefore keeps the historical defaults.
export const SCRIPT_PARAMETERS_SCHEMA = 1
const keys = {
  mode: prefix + 'answer-mode',
  answer: prefix + 'answer-key',
  manualAnswerCount: prefix + 'manual-answer-count',
  panelEnabled: prefix + 'panel-enabled',
  panelMode: 'script.ui.panelMode',
  panelKey: 'script.ui.panelShortcut',
  exitKey: 'script.ui.exitShortcut',
  // 深度思考直接用客户端真正读取的键：托管脚本没有本地 config.json，
  // 不写进参数就等于永远关闭（请求里没有 deepThinking，服务端只能走普通搜题）。
  deepThinking: 'cx.new.study.deepThinking',
}

const modifiers = ['Ctrl', 'Alt', 'Shift']
const namedBases = ['Space', 'Enter', 'Insert', 'Delete', 'Home', 'End', 'PageUp', 'PageDown', 'ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight']
function shortcutBase(value) {
  const upper = value.toUpperCase()
  if (/^(?:[A-Z0-9]|F(?:[1-9]|1[0-9]|2[0-4]))$/u.test(upper)) return upper
  if (value === ' ') return 'Space'
  const alias = /^(?:up|down|left|right)$/iu.test(value) ? 'arrow' + value : value
  return namedBases.find(key => key.toLowerCase() === alias.toLowerCase()) || ''
}

export function normalizeInteractionShortcut(value) {
  if (typeof value !== 'string' || !value) return ''
  const used = new Set()
  let base = ''
  for (const part of value.split('+')) {
    const modifier = modifiers.find(key => key.toLowerCase() === part.toLowerCase())
    if (modifier) {
      if (used.has(modifier)) return ''
      used.add(modifier)
    } else {
      if (base) return ''
      base = shortcutBase(part)
      if (!base) return ''
    }
  }
  if (!base || (used.has('Ctrl') && (base === 'W' || base === 'Q' || base === 'R' || base === 'F4')) ||
    (used.has('Ctrl') && used.has('Shift') && (base === 'I' || base === 'J')) ||
    base === 'F5' || base === 'F11' || base === 'F12' ||
    (used.has('Alt') && (base === 'Space' || base === 'ArrowLeft' || base === 'ArrowRight' || /^F\d+$/u.test(base)))) return ''
  return [...modifiers.filter(key => used.has(key)), base].join('+')
}

export function interactionShortcutFromKey(event) {
  if (event.metaKey || event.getModifierState?.('AltGraph')) return ''
  // Shift+digit often changes event.key to punctuation; use its digit key.
  const digit = /^Digit([0-9])$/u.exec(event.code || '')
  return normalizeInteractionShortcut([
    event.ctrlKey && 'Ctrl', event.altKey && 'Alt', event.shiftKey && 'Shift', digit?.[1] || event.key,
  ].filter(Boolean).join('+'))
}

function optionName(name) {
  return name.toLowerCase().replace(/^common\.settings\.windows-/u, '').replace(/[-_]/gu, '')
}

function isExitShortcutAlias(name) {
  return /^(?:selfdestructkeys?|selfdestructshortcut|destroykeys?)$/u.test(optionName(name))
}

function option(parameters, canonical, aliases = []) {
  if (Object.hasOwn(parameters, canonical)) return parameters[canonical]
  return Object.entries(parameters).find(([name]) => aliases.includes(optionName(name)))?.[1]
}

function displayedShortcut(value) {
  const key = Array.isArray(value) ? value[0] : value
  return typeof key === 'string' ? normalizeInteractionShortcut(key) || key : ''
}

export function isManualAnswerCount(value) {
  return Number.isSafeInteger(value) && value >= 1
}

export function scriptInteractionFromParameters(parameters = {}, { defaultManualAnswerCount = 1 } = {}) {
  const mode = option(parameters, keys.mode, ['answermode'])
  const enabled = option(parameters, keys.panelEnabled, ['panelenabled'])
  const panelMode = option(parameters, keys.panelMode, ['panelmode'])
  const count = parameters[keys.manualAnswerCount]
  const oldThreads = Number.parseInt(String(parameters[prefix + 'answer-threads']), 10)
  const deepOff = value => value === false || value === 'false'
  const deepThinkingDisabled = Object.hasOwn(parameters, keys.deepThinking)
    ? deepOff(parameters[keys.deepThinking])
    : Object.entries(parameters).some(([name, value]) => optionName(name) === 'deepthinking' && deepOff(value))
  return {
    answerMode: mode === 'manual' ? 'manual' : 'auto',
    answerKey: displayedShortcut(option(parameters, keys.answer, ['answerkey'])),
    manualAnswerCount: isManualAnswerCount(count) ? count :
      Number.isFinite(oldThreads) ? Math.max(1, Math.min(4, oldThreads)) : defaultManualAnswerCount,
    exitKey: displayedShortcut(option(parameters, keys.exitKey, ['selfdestructkeys', 'selfdestructkey', 'selfdestructshortcut', 'destroykeys', 'destroykey'])),
    panelMode: ['always', 'hold', 'never'].includes(panelMode) ? panelMode :
      (enabled === false || enabled === 'false' || Object.hasOwn(parameters, '--no-panel')) ? 'never' : 'always',
    panelKey: displayedShortcut(option(parameters, keys.panelKey, ['panelkey', 'panelshortcut'])),
    // 托管脚本默认开启深度思考：老脚本参数里没有这个键时也按开启处理，
    // 只有显式写过 false 才算关闭。
    deepThinking: !deepThinkingDisabled,
  }
}

export function validateScriptInteraction(fields) {
  if (fields.answerMode === 'manual' && Object.hasOwn(fields, 'manualAnswerCount') &&
      !isManualAnswerCount(fields.manualAnswerCount)) return '一次答几题必须填写正整数。'
  const shortcuts = [
    ['答题按键', fields.answerMode === 'manual', fields.answerKey, fields.answerMode === 'manual'],
    ['自毁按键', false, fields.exitKey, true],
    ['面板切换按键', fields.panelMode === 'hold', fields.panelKey, fields.panelMode === 'hold'],
  ]
  const used = new Map()
  for (const [label, required, value, active] of shortcuts) {
    if (!active) continue
    if (!value) {
      if (required) return '请录制' + label + '。'
      continue
    }
    const key = normalizeInteractionShortcut(value)
    if (!key) return label + '不受支持，或会触发/干扰考试客户端，请换一个组合重新录制。'
    if (used.has(key)) return label + '不能与' + used.get(key) + '相同。'
    used.set(key, label)
  }
  return ''
}

function stripExitShortcutAliases(value) {
  if (Array.isArray(value)) return value.map(stripExitShortcutAliases)
  if (!value || typeof value !== 'object') return value
  return Object.fromEntries(Object.entries(value)
    .filter(([name]) => name !== keys.exitKey && !isExitShortcutAlias(name))
    .map(([name, entry]) => [name, stripExitShortcutAliases(entry)]))
}

export function buildScriptInteractionParameters(parameters, fields, { preserveLegacyManualAnswerCount = false } = {}) {
  const ownedOptions = new Set(Object.values(keys))
  const aliases = new Set(['answermode', 'answerkey', 'panelmode', 'panelenabled', 'panelkey', 'panelshortcut', 'nopanel', 'deepthinking'])
  const result = Object.fromEntries(Object.entries(stripExitShortcutAliases(parameters))
    .filter(([name]) => !ownedOptions.has(name) && !aliases.has(optionName(name))))
  result[keys.mode] = fields.answerMode === 'manual' ? 'manual' : 'auto'
  // 面板必须“存在但默认不可见”才能按键切换：hold 为兼容旧值的协议标识，也要挂上面板；
  // 由面板切换按键控制实际可见性。
  result[keys.panelEnabled] = fields.panelMode !== 'never'
  result[keys.panelMode] = fields.panelMode
  // 显式写布尔值：缺键按开启处理，只有 false 才关闭。
  result[keys.deepThinking] = fields.deepThinking !== false
  if (fields.answerMode === 'manual' && fields.answerKey) result[keys.answer] = normalizeInteractionShortcut(fields.answerKey)
  if (fields.answerMode === 'manual' && isManualAnswerCount(fields.manualAnswerCount) &&
      (!preserveLegacyManualAnswerCount || isManualAnswerCount(parameters[keys.manualAnswerCount]))) {
    result[keys.manualAnswerCount] = fields.manualAnswerCount
  }
  // Always write the canonical field in the current schema, including an
  // explicit empty string when the user cleared the self-destruct shortcut.
  result[keys.exitKey] = fields.exitKey ? normalizeInteractionShortcut(fields.exitKey) : ''
  if (fields.panelMode === 'hold' && fields.panelKey) result[keys.panelKey] = normalizeInteractionShortcut(fields.panelKey)
  return result
}

export function buildScriptDebugParameters(parameters, enabled) {
  const result = { ...parameters }
  if (enabled === true) result['script.ui.debugMode'] = true
  else delete result['script.ui.debugMode']
  return result
}
