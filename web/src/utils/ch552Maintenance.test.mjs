import test from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, readdirSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const repo = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const project = resolve(repo, 'firmware/Ch552WebHid')
const published = resolve(repo, 'web/public/firmware/ch552-webhid')
const manifest = JSON.parse(readFileSync(resolve(published, 'manifest.json')))
const image = readFileSync(resolve(published, 'system.bin'))

test('CH552 v2 publishes only a checked system payload and offline pages', () => {
  const files = ['flash.html', 'manifest.json', 'recover.html', 'recovery.json', 'system.bin']
  assert.deepEqual(readdirSync(published).sort(), files)
  for (const name of files) {
    assert.deepEqual(readFileSync(resolve(published, name)), readFileSync(resolve(project, name)), name)
  }
  const factory = readFileSync(resolve(project, 'Ch552WebHid.bin'))
  const hash = createHash('sha256').update(image).digest()
  assert.equal(factory.length, 0x3800)
  assert.equal(manifest.base, 0x1780)
  assert.equal(manifest.maxConfig, 0x3800 - 0x2e00 - 16)
  assert.equal(manifest.base + image.length, 0x2de0)
  assert.equal(manifest.bytes, image.length)
  assert.equal(manifest.sha256, hash.toString('hex'))
  assert.deepEqual(factory.subarray(manifest.base, 0x2de0), image)
  assert.deepEqual(factory.subarray(0x2de0, 0x2dfe), hash.subarray(0, 30))
  assert.equal(factory.readUInt16LE(0x2dfe), 0xa55a)
  assert.equal(factory.toString('ascii', 0x2e00, 0x2e04), 'TKHW')
  assert.equal(factory.readUInt16LE(0x2e04), manifest.configVersion)
  const approvals = readFileSync(resolve(project, 'v2/Approved.h'), 'utf8')
  const values = approvals.match(/approved_hash\[32\] = \{([^}]+)\}/)[1].match(/0x[\da-f]{2}/g)
  assert.deepEqual(Buffer.from(values.map(Number)), hash)
  const header = image.subarray(-16)
  assert.equal(header.toString('ascii', 0, 4), 'TK21')
  assert.equal(header.readUInt16LE(6), manifest.base)
  assert.equal(header.readUInt16LE(8), 0x2de0)
  assert.deepEqual([...header.subarray(12)], [manifest.version, manifest.boot1, manifest.app, manifest.configVersion])
})

test('both WebHID pages contain exactly the approved recovery package, without factory or legacy operations', () => {
  const pack = JSON.parse(readFileSync(resolve(published, 'recovery.json')))
  assert.deepEqual(pack.manifest, manifest)
  assert.deepEqual(Buffer.from(pack.image, 'base64'), image)
  assert.deepEqual([manifest.protocol, manifest.usagePage, manifest.usage], [0x21, 0xff52, 2])
  for (const name of ['flash.html', 'recover.html']) {
    const page = readFileSync(resolve(published, name), 'utf8')
    assert.ok(page.includes(JSON.stringify(pack)))
    assert.equal(page.includes('data-repair="true"'), name === 'recover.html')
    assert.doesNotMatch(page, /CH552ISP|WCHISP|sendFeatureReport|HidKeyboard\.bin|Ch552WebHid\.(bin|hex)|<script\s+src=|navigator\.usb/)
  }
})
