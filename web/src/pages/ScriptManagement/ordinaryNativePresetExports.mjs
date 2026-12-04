export const panelPrefix = 'common.settings.windows-panel-'
export const panelFields = ['enabled', 'collapsed', 'top', 'right', 'width', 'theme']
export const numberLimits = { top: [0, 10000], right: [0, 10000], width: [320, 800] }
const themes = ['pink', 'blue', 'green']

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

export function buildOrdinaryNativeOutputs({ nativePath, dataDir, enabled, collapsed, top, right, width, theme }) {
  if (!isOrdinaryWindowsPath(nativePath, true)) throw new Error('请填写有效的 chaoxing_plus.exe 完整路径。')
  if (!isOrdinaryWindowsPath(dataDir)) throw new Error('请输入有效的普通 Windows 数据目录。')
  if (!themes.includes(theme)) throw new Error('请选择支持的面板主题。')
  const topValue = integerField(top, 'top', '顶部距离')
  const rightValue = integerField(right, 'right', '右侧距离')
  const widthValue = integerField(width, 'width', '宽度')
  const cli = [
    quoteWindowsArgument(nativePath), '--data-dir', quoteWindowsArgument(dataDir),
    enabled ? '--panel' : '--no-panel', collapsed ? '--panel-collapsed' : '--panel-expanded',
    '--panel-top', topValue, '--panel-right', rightValue, '--panel-width', widthValue, '--panel-theme', theme,
  ].join(' ')
  const json = JSON.stringify({ dataDir, settings: {
    [panelPrefix + 'enabled']: enabled, [panelPrefix + 'collapsed']: collapsed,
    [panelPrefix + 'top']: topValue, [panelPrefix + 'right']: rightValue,
    [panelPrefix + 'width']: widthValue, [panelPrefix + 'theme']: theme,
  } }, null, 2)
  return { cli, json }
}
