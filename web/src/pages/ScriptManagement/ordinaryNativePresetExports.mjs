export const panelPrefix = 'common.settings.windows-panel-'
export const defaultDataDir = 'chaoxing_plus_data'
export const isNetworkPath = value => typeof value === 'string' && /^[\\/]{2}/u.test(value)
export const panelFields = ['enabled', 'collapsed', 'top', 'right', 'width', 'theme']
export const numberLimits = { top: [0, 10000], right: [0, 10000], width: [320, 800] }
const themes = ['pink', 'blue', 'green']
const switchChoices = [[true, '启用'], [false, '停用']]
const study = 'cx.new.study.'
const browserFields = [
  ['common.settings.extension-enabled', '启用浏览器扩展', switchChoices],
  ['common.settings.windows-answer-threads', '答题并发数', [1, 2, 3, 4].map(n => [n, String(n)])],
  [study + 'enableAnswer', '自动答题', switchChoices],
  [study + 'enableAIFallbackAnswer', 'AI 兜底搜题', switchChoices],
  [study + 'useAsyncTikuSearch', '搜题方式', [[true, '异步'], [false, '同步']]],
  [study + 'aiFallbackFailureAction', 'AI 兜底失败后', [['pause', '停留当前页'], ['skip', '继续后续流程']]],
  [study + 'enableLocalQuestionCache', '本地题库缓存', switchChoices],
]
export const advancedFields = browserFields.map(([key, label, choices]) => ({ key, label, choices }))
export const numericSettingKeys = new Set([
  ...Object.keys(numberLimits).map(key => panelPrefix + key),
  'common.settings.windows-answer-threads',
])
const v1 = 'ordinary-native-options/v1'
const v2 = 'ordinary-native-options/v2'
const panelSettingKeys = panelFields.map(key => panelPrefix + key)

export function getAdvancedSettings(settings) {
  return Object.fromEntries(advancedFields.filter(({ key }) => Object.hasOwn(settings, key))
    .map(({ key }) => [key, settings[key]]))
}

function validAdvanced(settings) {
  return settings !== null && typeof settings === 'object' && !Array.isArray(settings)
    && Object.entries(settings).every(([name, value]) =>
      advancedFields.find(({ key }) => key === name)?.choices.some(([allowed]) => allowed === value))
}

export function presetSchema(settings) {
  return Object.keys(getAdvancedSettings(settings)).length ? v2 : v1
}

export function validOrdinaryNativeConfig(config, { stored = false } = {}) {
  if (!config || Array.isArray(config) || Object.keys(config).length !== 2
    || !Object.hasOwn(config, 'dataDir') || !Object.hasOwn(config, 'settings')
    || (!stored && isNetworkPath(config.dataDir))
    || !isOrdinaryWindowsPath(config.dataDir) || !validPanel(config.settings)) return false
  const advanced = Object.fromEntries(Object.entries(config.settings).filter(([key]) => !panelSettingKeys.includes(key)))
  return validAdvanced(advanced)
}

// Keep this subset aligned with the standalone Windows parameter generator and the preset API.
export function isOrdinaryWindowsPath(value, executable = false) {
  if (typeof value !== 'string' || !value || value.length > 1023 || value.trim() !== value || value.startsWith('-')
    || /[\uD800-\uDFFF"<>|?*!%^&;$]/u.test(value)) return false
  for (const character of value) {
    const code = character.codePointAt(0)
    if (code < 32 || code === 127) return false
  }
  const path = value.replace(/\//g, '\\')
  const driveRoot = /^[A-Za-z]:\\/u.test(path)
  const unc = /^\\\\([^\\]+)\\([^\\]+)(?:\\(.*))?$/u.exec(path)
  const uncRoot = unc && !['.', '..'].includes(unc[1]) && !['.', '..', 'pipe', 'mailslot'].includes(unc[2].toLowerCase())
  if ((path.startsWith('\\') && !uncRoot) || (path.includes(':') && (!driveRoot || path.slice(2).includes(':')))) return false
  if (executable && (!(driveRoot || (uncRoot && unc[3])) || !/\\chaoxing_plus\.exe$/iu.test(path))) return false
  const rest = driveRoot ? path.slice(3) : uncRoot ? unc[3] || '' : path
  return rest.split('\\').every(part => !part || part === '.' || part === '..'
    || (!/[ .]$/u.test(part) && !/^(?:CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:\.|$)/iu.test(part)))
}

export function validPanel(settings) {
  return typeof settings?.[panelPrefix + 'enabled'] === 'boolean' && typeof settings[panelPrefix + 'collapsed'] === 'boolean'
    && themes.includes(settings[panelPrefix + 'theme'])
    && Object.entries(numberLimits).every(([name, [min, max]]) => {
      const value = settings[panelPrefix + name]
      return Number.isInteger(value) && value >= min && value <= max
    })
}

function integerField(value, name, label) {
  const [min, max] = numberLimits[name]
  const number = Number(value)
  if (!/^\d+$/u.test(value) || !Number.isSafeInteger(number) || number < min || number > max) {
    throw new Error(label + '须为 ' + min + '–' + max + ' 的整数。')
  }
  return number
}

// Win32 argument quoting; this output is not shell syntax and is never executed here.
function quoteWindowsArgument(value) {
  return '"' + value.replace(/(\\*)"/g, '$1$1\\"').replace(/(\\+)$/g, '$1$1') + '"'
}

export function buildOrdinaryNativeOutputs({ nativePath, dataDir, enabled, collapsed, top, right, width, theme, advanced = {} }) {
  if (!validAdvanced(advanced)) throw new Error('普通会话设置无效。')
  const jsonOnly = Object.keys(advanced).length > 0
  if (!jsonOnly && !isOrdinaryWindowsPath(nativePath, true)) throw new Error('请填写有效的 chaoxing_plus.exe 完整路径。')
  if (isNetworkPath(dataDir)) throw new Error('数据目录不支持网络共享路径，请使用本机目录。')
  if (!isOrdinaryWindowsPath(dataDir)) throw new Error('请输入有效的普通 Windows 数据目录。')
  if (dataDir.toLowerCase() === defaultDataDir && isNetworkPath(nativePath) && isOrdinaryWindowsPath(nativePath, true)) {
    throw new Error('EXE 位于网络共享目录，请另外指定本机数据目录。')
  }
  if (typeof enabled !== 'boolean' || typeof collapsed !== 'boolean') throw new Error('请选择有效的面板开关。')
  if (!themes.includes(theme)) throw new Error('请选择支持的面板主题。')
  const topValue = integerField(top, 'top', '顶部距离')
  const rightValue = integerField(right, 'right', '右侧距离')
  const widthValue = integerField(width, 'width', '宽度')
  const cli = jsonOnly ? '' : [
    quoteWindowsArgument(nativePath), '--data-dir', quoteWindowsArgument(dataDir),
    enabled ? '--panel' : '--no-panel', collapsed ? '--panel-collapsed' : '--panel-expanded',
    '--panel-top', topValue, '--panel-right', rightValue, '--panel-width', widthValue, '--panel-theme', theme,
  ].join(' ')
  const json = JSON.stringify({ dataDir, settings: {
    [panelPrefix + 'enabled']: enabled, [panelPrefix + 'collapsed']: collapsed,
    [panelPrefix + 'top']: topValue, [panelPrefix + 'right']: rightValue,
    [panelPrefix + 'width']: widthValue, [panelPrefix + 'theme']: theme,
    ...advanced,
  } }, null, 2)
  return { cli, json, jsonOnly }
}
