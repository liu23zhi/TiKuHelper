#!/usr/bin/env node
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync, mkdirSync } from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { spawnSync } from 'node:child_process'
import {
  HID_FIRMWARE_LAYOUT,
  buildFirmwareManifest,
  encodeFirmwareRecord,
  sha256Hex,
} from '../../../web/src/utils/hidFirmwareImage.mjs'
import { writeFirmwareHeader } from './generate-firmware-header.mjs'

const toolsDir = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(toolsDir, '../../..')
const sketchDir = path.resolve(toolsDir, '..')
const outputDir = path.join(repoRoot, 'web', 'public', 'firmware', 'hid-keyboard')
const defaultFqbn = 'CH55xDuino:mcs51:ch552:clock=24internal,usb_settings=user148,bootloader_pin=p36'
const args = new Map()
for (let index = 2; index < process.argv.length; index += 1) {
  const arg = process.argv[index]
  if (arg.startsWith('--')) args.set(arg.slice(2), process.argv[index + 1] || 'true')
}
const fqbn = args.get('fqbn') || defaultFqbn
const version = args.get('version') || '2026.12.28.5'

function parseIntelHex(text) {
  const bytes = new Map()
  let upper = 0
  let eof = false
  for (const [lineIndex, rawLine] of text.split(/\r?\n/).entries()) {
    const line = rawLine.trim()
    if (!line) continue
    if (!line.startsWith(':')) throw new Error(`HEX 第 ${lineIndex + 1} 行缺少冒号`)
    if (line.length % 2 === 0) throw new Error(`HEX 第 ${lineIndex + 1} 行长度无效`)
    const record = Uint8Array.from(line.slice(1).match(/.{2}/g) || [], part => Number.parseInt(part, 16))
    if (record.length < 5 || record.some(Number.isNaN)) throw new Error(`HEX 第 ${lineIndex + 1} 行格式无效`)
    const count = record[0]
    if (record.length !== count + 5) throw new Error(`HEX 第 ${lineIndex + 1} 行字节数不符`)
    if ((record.reduce((sum, byte) => (sum + byte) & 0xff, 0)) !== 0) throw new Error(`HEX 第 ${lineIndex + 1} 行校验失败`)
    const offset = (record[1] << 8) | record[2]
    const type = record[3]
    const data = record.slice(4, 4 + count)
    if (type === 0) {
      for (let index = 0; index < data.length; index += 1) {
        const address = upper + offset + index
        bytes.set(address, data[index])
      }
    } else if (type === 1) {
      eof = true
      break
    } else if (type === 2 && data.length === 2) {
      upper = ((data[0] << 8) | data[1]) << 4
    } else if (type === 4 && data.length === 2) {
      upper = ((data[0] << 8) | data[1]) << 16
    }
  }
  if (!eof) throw new Error('HEX 缺少 EOF 记录')
  const maxAddress = Math.max(...bytes.keys()) + 1
  const image = new Uint8Array(maxAddress).fill(0xff)
  for (const [address, byte] of bytes) image[address] = byte
  return image
}

async function main() {
  await writeFirmwareHeader()
  const buildDir = mkdtempSync(path.join(os.tmpdir(), 'hid-keyboard-'))
  try {
    const result = spawnSync('arduino-cli', [
      'compile',
      '--clean',
      '--fqbn',
      fqbn,
      '--build-path',
      buildDir,
      sketchDir,
    ], { stdio: 'inherit', windowsHide: true })
    if (result.error) throw result.error
    if (result.status !== 0) throw new Error(`arduino-cli compile 失败，退出码 ${result.status}`)

    const hexFiles = readdirSync(buildDir).filter(name => name.endsWith('.hex') && !/with_bootloader/i.test(name))
    if (hexFiles.length !== 1) throw new Error(`需要恰好一个编译出的 HEX，实际为 ${hexFiles.length} 个`)
    const raw = parseIntelHex(readFileSync(path.join(buildDir, hexFiles[0]), 'utf8'))
    const codeEnd = raw.length
    if (codeEnd > HID_FIRMWARE_LAYOUT.codeLimit) {
      throw new Error(`固件代码结束地址 0x${codeEnd.toString(16)} 超过配置区起点 0x${HID_FIRMWARE_LAYOUT.codeLimit.toString(16)}`)
    }

    const image = new Uint8Array(HID_FIRMWARE_LAYOUT.imageSize).fill(0xff)
    image.set(raw, 0)
    const placeholder = buildFirmwareManifest({ firmwareVersion: version, imageSha256: '0'.repeat(64) })
    const defaultRecord = encodeFirmwareRecord(placeholder, {
      action: 'url',
      format: 'url',
      command: '',
      imeMode: HID_FIRMWARE_LAYOUT.defaultImeMode,
    })
    image.set(defaultRecord, HID_FIRMWARE_LAYOUT.config.address)

    const imageSha256 = await sha256Hex(image)
    const manifest = buildFirmwareManifest({ firmwareVersion: version, imageSha256 })
    mkdirSync(outputDir, { recursive: true })
    writeFileSync(path.join(outputDir, manifest.imageFile), image)
    writeFileSync(path.join(outputDir, 'manifest.json'), `${JSON.stringify(manifest, null, 2)}\n`)
    console.log(`Web firmware image: ${path.join(outputDir, manifest.imageFile)} (${image.length} bytes)`)
    console.log(`Code end: 0x${codeEnd.toString(16)} / 0x${HID_FIRMWARE_LAYOUT.codeLimit.toString(16)}`)
    console.log(`SHA-256: ${imageSha256}`)
  } finally {
    rmSync(buildDir, { recursive: true, force: true })
  }
}

main().catch(error => {
  console.error(error instanceof Error ? error.message : String(error))
  process.exit(1)
})
