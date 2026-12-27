import { readFile, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { HID_FIRMWARE_LAYOUT } from '../../../web/src/utils/hidFirmwareImage.mjs'

const toolsDir = path.dirname(fileURLToPath(import.meta.url))
const sketchDir = path.resolve(toolsDir, '..')

export function firmwareHeaderSource(layout = HID_FIRMWARE_LAYOUT) {
  const magic = layout.config.magic
  const defaultImeMacro = layout.defaultImeMode === 'altCode'
    ? 'FW_IME_MODE_ALT_CODE'
    : 'FW_IME_MODE_CAPS_LOCK'
  return `/* Generated from web/src/utils/hidFirmwareImage.mjs by tools/generate-firmware-header.mjs. */
#ifndef FIRMWARE_GENERATED_H
#define FIRMWARE_GENERATED_H

#define FW_IMAGE_SIZE 0x${layout.imageSize.toString(16).toUpperCase()}U
#define FW_CODE_LIMIT 0x${layout.codeLimit.toString(16).toUpperCase()}U
#define FW_RUN_COMMAND_LIMIT ${layout.runCommandLimit}U
#define FW_CONFIG_ADDR 0x${layout.config.address.toString(16).toUpperCase()}U
#define FW_CONFIG_SLOT_SIZE 0x${layout.config.slotSize.toString(16).toUpperCase()}U
#define FW_RECORD_HEADER_SIZE ${layout.config.headerSize}U
#define FW_RECORD_VERSION ${layout.config.recordVersion}U
#define FW_MAX_COMMAND_BYTES 0x${layout.config.maxCommandBytes.toString(16).toUpperCase()}U

#define FW_RECORD_MAGIC_0 0x${magic[0].toString(16).toUpperCase().padStart(2, '0')}U
#define FW_RECORD_MAGIC_1 0x${magic[1].toString(16).toUpperCase().padStart(2, '0')}U
#define FW_RECORD_MAGIC_2 0x${magic[2].toString(16).toUpperCase().padStart(2, '0')}U
#define FW_RECORD_MAGIC_3 0x${magic[3].toString(16).toUpperCase().padStart(2, '0')}U

#define FW_ACTION_URL ${layout.actions.url}U
#define FW_ACTION_SCRIPT ${layout.actions.script}U

#define FW_FORMAT_URL ${layout.formats.url}U
#define FW_FORMAT_PS1 ${layout.formats.ps1}U
#define FW_FORMAT_HTA ${layout.formats.hta}U

#define FW_IME_MODE_ALT_CODE ${layout.imeModes.altCode}U
#define FW_IME_MODE_CAPS_LOCK ${layout.imeModes.capsLock}U
#define FW_IME_MODE_DEFAULT ${defaultImeMacro}

#define FW_DEFAULT_URL ${JSON.stringify(layout.defaultUrl)}

#define FW_UPDATER_USAGE_PAGE 0x${layout.usb.hid.usagePage.toString(16).toUpperCase()}U
#define FW_UPDATER_USAGE ${layout.usb.hid.usage}U
#define FW_UPDATER_FEATURE_SIZE ${layout.usb.hid.featureReportSize}U
#define FW_UPDATER_PROTOCOL_VERSION ${layout.usb.hid.protocolVersion}U

#endif
`
}

export async function writeFirmwareHeader() {
  const target = path.join(sketchDir, 'FirmwareGenerated.h')
  let current = ''
  try { current = await readFile(target, 'utf8') } catch {}
  const next = firmwareHeaderSource()
  if (current !== next) await writeFile(target, next)
  return target
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  console.log(await writeFirmwareHeader())
}
