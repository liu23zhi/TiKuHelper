const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs'), os = require('node:os'), path = require('node:path')
const { spawnSync } = require('node:child_process')
const { root, checkIntegration } = require('./workflow-contract.cjs')
test('S03 runs in the integration job with its locked UI dependencies', () => {
  checkIntegration('test:integration:s03', 'run-s03-proxy-flow.cjs')
})
test('Proxy integration runner propagates compiler failure and never proceeds to the native check', () => {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'tikuhelper-s03-runner-contract-'))
  try {
    const fake = path.join(temp, 'go-failure')
    fs.writeFileSync(fake, '#!/bin/sh\nprintf "S03_COMPILE_FAILURE_FIXTURE\\n" >&2\nexit 23\n', { mode: 0o755 })
    const result = spawnSync(process.execPath, [path.join(root, 'web/scripts/run-s03-proxy-flow.cjs')], {
      cwd: root, encoding: 'utf8', timeout: 15000, env: { ...process.env, TIKU_S03_GO_BINARY: fake },
    })
    assert.ifError(result.error)
    assert.equal(result.status, 23)
    assert.match(result.stderr, /S03_COMPILE_FAILURE_FIXTURE/)
    assert.doesNotMatch(result.stdout, /TAP version|IntelligentImportProxyFlow/)
  } finally {
    assert.equal(path.dirname(path.resolve(temp)), path.resolve(os.tmpdir()))
    assert.ok(path.basename(temp).startsWith('tikuhelper-s03-runner-contract-'))
    fs.rmSync(temp, { recursive: true, force: true })
  }
})
