import test from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, readdirSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { verifyFirmwareManifest, verifySegmentHeader } from './hidFirmwareImage.mjs'

const repo = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const project = resolve(repo, 'firmware/Ch552WebHid')
const published = resolve(repo, 'web/public/firmware/ch552-webhid')
const manifest = JSON.parse(readFileSync(resolve(published, 'manifest.json'), 'utf8'))

const sha256 = (buf) => createHash('sha256').update(buf).digest('hex')

test('CH552 v3 publishes unified Boot0+OnlyA+Boot0Copier outputs and admin-only maintenance pages', () => {
  verifyFirmwareManifest(manifest)
  const expectedFiles = [
    'Boot0.bin',
    'Boot0Copier.bin',
    'Ch552WebHid.bin',
    'Ch552WebHid.hex',
    'Ch552WebHid.zip',
    'OnlyA.bin',
    'flash.html',
    'manifest.json',
    'recover.html',
  ]
  assert.deepEqual(readdirSync(published).sort(), expectedFiles)

  for (const name of ['Boot0.bin', 'OnlyA.bin', 'Boot0Copier.bin', 'Ch552WebHid.bin', 'Ch552WebHid.hex', 'manifest.json', 'flash.html', 'recover.html']) {
    assert.deepEqual(readFileSync(resolve(published, name)), readFileSync(resolve(project, name)), name)
  }

  const boot0 = new Uint8Array(readFileSync(resolve(published, 'Boot0.bin')))
  const onlyA = new Uint8Array(readFileSync(resolve(published, 'OnlyA.bin')))
  const copier = new Uint8Array(readFileSync(resolve(published, 'Boot0Copier.bin')))
  const full = new Uint8Array(readFileSync(resolve(published, 'Ch552WebHid.bin')))

  assert.equal(boot0.length, 6656)
  assert.equal(onlyA.length, 5632)
  assert.equal(copier.length, 1024)
  assert.equal(full.length, 14336)

  const b0 = verifySegmentHeader(boot0, 'CXB0')
  const oa = verifySegmentHeader(onlyA, 'CXA1')
  const cp = verifySegmentHeader(copier, 'CXCP')
  assert.equal(b0.version, manifest.boot0Version)
  assert.equal(b0.abi, manifest.boot0Abi)
  assert.equal(oa.version, manifest.appVersion)
  assert.equal(cp.version, manifest.copierVersion)

  assert.equal(sha256(boot0), manifest.partitions.boot0.sha256)
  assert.equal(sha256(onlyA), manifest.partitions.onlyA.sha256)
  assert.equal(sha256(copier), manifest.partitions.copier.sha256)
  assert.equal(sha256(full), manifest.fullImage.sha256)
  assert.match(manifest.boot0DigestHex, /^[0-9A-F]{16}$/)
  assert.match(manifest.onlyADigestHex, /^[0-9A-F]{16}$/)
  assert.equal(manifest.boot0DigestHex, Buffer.from(boot0.subarray(0x40 + 16, 0x40 + 24)).toString('hex').toUpperCase())
  assert.equal(manifest.onlyADigestHex, Buffer.from(onlyA.subarray(5632 - 32 + 16, 5632 - 32 + 24)).toString('hex').toUpperCase())

  // Full 14 KiB image embeds Boot0 + OnlyA + default Config v2 ('TKHW', ver=2).
  assert.deepEqual(full.subarray(0, 6656), boot0)
  assert.deepEqual(full.subarray(6656, 6656 + 5632), onlyA)
  assert.equal(Buffer.from(full.subarray(0x3000, 0x3004)).toString('ascii'), 'TKHW')
  assert.equal(full[0x3004], 2)
})

test('admin-only WebHID maintenance pages embed v3 package, custom test flash, and WCHISPStudio guidance', () => {
  assert.equal(manifest.protocol, 0x30)
  assert.equal(manifest.usagePage, 0xff52)
  assert.equal(manifest.usage, 2)
  for (const name of ['flash.html', 'recover.html']) {
    const page = readFileSync(resolve(published, name), 'utf8')
    assert.ok(page.includes(manifest.partitions.boot0.sha256), `${name} embeds Boot0 manifest metadata`)
    assert.ok(page.includes(manifest.partitions.onlyA.sha256), `${name} embeds OnlyA manifest metadata`)
    assert.match(page, /WCHISPStudio/, `${name} includes admin WCHISPStudio recovery guide`)
    assert.doesNotMatch(page, /HidKeyboard\.bin|<script\s+src=|navigator\.usb/)
  }
})
