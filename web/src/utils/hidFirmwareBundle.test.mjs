import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  AUX_DEVICE_AUTHORIZE_ENDPOINT,
  AUX_FIRMWARE_CURRENT_ENDPOINT,
  authorizeAuxDeviceSn,
  downloadAuxFirmwarePart,
  loadCurrentFirmwareInfo,
} from './hidFirmwareBundle.mjs'

const testDir = dirname(fileURLToPath(import.meta.url))
const pubDir = resolve(testDir, '../../public/firmware/ch552-webhid')

async function loadFixtureAssets() {
  const [manifestText, boot0, onlyA, copier] = await Promise.all([
    readFile(resolve(pubDir, 'manifest.json'), 'utf8'),
    readFile(resolve(pubDir, 'Boot0.bin')),
    readFile(resolve(pubDir, 'OnlyA.bin')),
    readFile(resolve(pubDir, 'Boot0Copier.bin')),
  ])
  return {
    manifest: JSON.parse(manifestText),
    parts: {
      'Boot0.bin': new Uint8Array(boot0),
      'OnlyA.bin': new Uint8Array(onlyA),
      'Boot0Copier.bin': new Uint8Array(copier),
    },
  }
}

test('loadCurrentFirmwareInfo fetches server current firmware manifest with credentials', async () => {
  const { manifest } = await loadFixtureAssets()
  const calls = []
  const fakeFetch = async (url, init) => {
    calls.push([url, init])
    return {
      ok: true,
      status: 200,
      async json() {
        return {
          source: 'embedded',
          version: manifest.version,
          boot0Version: manifest.boot0Version,
          boot0Abi: manifest.boot0Abi,
          boot1Version: manifest.boot1Version,
          appVersion: manifest.appVersion,
          copierVersion: manifest.copierVersion,
          manifest,
        }
      },
    }
  }
  const loaded = await loadCurrentFirmwareInfo(fakeFetch)
  assert.equal(calls[0][0], AUX_FIRMWARE_CURRENT_ENDPOINT)
  assert.equal(calls[0][1].credentials, 'include')
  assert.equal(calls[0][1].cache, 'no-store')
  assert.equal(loaded.version, manifest.version)
  assert.equal(loaded.boot0Version, manifest.boot0Version)
  assert.equal(loaded.appVersion, manifest.appVersion)
})

test('authorizeAuxDeviceSn posts normalized chip SN and surfaces 403 blacklist/whitelist rejections', async () => {
  let received
  const okFetch = async (url, init) => {
    received = { url, init }
    return { ok: true, status: 200, async json() { return { allowed: true, sn: '1A2B3C4D' } } }
  }
  const okRes = await authorizeAuxDeviceSn({ id: '1a2b3c4d', boot0Version: 1, boot0Abi: 1, appVersion: 1 }, okFetch)
  assert.equal(received.url, AUX_DEVICE_AUTHORIZE_ENDPOINT)
  assert.equal(JSON.parse(received.init.body).sn, '1A2B3C4D')
  assert.equal(okRes.allowed, true)

  const deniedFetch = async () => ({
    ok: false,
    status: 403,
    async json() { return { allowed: false, reason: '该设备不在白名单中' } },
  })
  await assert.rejects(
    () => authorizeAuxDeviceSn({ id: 'DEADBEEF', boot0Version: 1, boot0Abi: 1, appVersion: 1 }, deniedFetch),
    /不在白名单/,
  )
})

test('downloadAuxFirmwarePart allows only verified Boot0/OnlyA/Boot0Copier segments and blocks full 14 KiB images', async () => {
  const { manifest, parts } = await loadFixtureAssets()
  await assert.rejects(
    () => downloadAuxFirmwarePart('Ch552WebHid.bin', manifest, { sn: '1A2B3C4D', fetchImpl: async () => { throw new Error('must not fetch') } }),
    /不允许通过 WebHID 下载/,
  )

  const calls = []
  const fakeFetch = async (url) => {
    calls.push(url)
    const name = decodeURIComponent(url.split('/file/')[1].split('?')[0])
    const bytes = parts[name]
    return {
      ok: true,
      status: 200,
      async arrayBuffer() { return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) },
    }
  }
  const onlyA = await downloadAuxFirmwarePart('OnlyA.bin', manifest, { sn: '1a2b3c4d', fetchImpl: fakeFetch })
  assert.equal(calls[0], '/api/aux-firmware/current/file/OnlyA.bin?sn=1A2B3C4D')
  assert.equal(onlyA.length, 5632)

  // Tampered bytes must fail SHA-256 verification.
  const tamperedFetch = async () => {
    const bad = parts['OnlyA.bin'].slice()
    bad[10] ^= 0xff
    return { ok: true, status: 200, async arrayBuffer() { return bad.buffer } }
  }
  await assert.rejects(
    () => downloadAuxFirmwarePart('OnlyA.bin', manifest, { sn: '1A2B3C4D', fetchImpl: tamperedFetch }),
    /SHA-256 摘要校验失败/,
  )
})
