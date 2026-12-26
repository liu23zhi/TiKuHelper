// Ant generates CSS in JS (including menus and dialogs outside #app). Read
// resolved colors after themeMode updates <html> so both renderers agree.
const palette = {
  colorPrimary: 'primary', colorPrimaryHover: 'primary-hover', colorPrimaryActive: 'primary-active',
  colorPrimaryBg: 'selected', colorPrimaryBgHover: 'hover', colorPrimaryBorder: 'control-border',
  colorLink: 'link', colorLinkHover: 'primary-hover', colorLinkActive: 'primary-active',
  colorInfo: 'info-fg',
  colorBgContainer: 'surface', colorBgElevated: 'surface-raised',
  colorBgContainerDisabled: 'disabled-bg', colorBgMask: 'overlay',
  colorText: 'text', colorTextSecondary: 'text-muted', colorTextTertiary: 'text-muted',
  colorTextPlaceholder: 'placeholder', colorTextDisabled: 'disabled-text',
  colorBorder: 'control-border', colorBorderSecondary: 'border', colorSplit: 'border',
  colorFillAlter: 'table-header', controlItemBgHover: 'hover', controlItemBgActive: 'selected',
  controlItemBgActiveHover: 'selected', fontFamily: 'console-font', fontFamilyCode: 'console-mono',
}

export function antTokens(root) {
  const styles = root && root.ownerDocument.defaultView.getComputedStyle(root)
  const token = { borderRadius: 8, borderRadiusLG: 12, controlHeight: 36, controlHeightLG: 44 }
  for (const [key, name] of Object.entries(palette)) {
    const value = styles?.getPropertyValue('--' + name).trim()
    if (value) token[key] = value
  }
  return token
}
