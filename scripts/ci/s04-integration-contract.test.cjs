const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs'), os = require('node:os'), path = require('node:path')
const { spawnSync } = require('node:child_process')
const { root, workflow, requiredStep, command } = require('./workflow-contract.cjs')
test('S04 reuses the service binary after the HTTP smoke test', () => {
  const { 'service-integration': integrationJob } = workflow('ci').jobs
  const smoke = requiredStep(integrationJob, step => step.run?.includes('scripts/ci/http-smoke.py'), 'HTTP smoke')
  assert.match(smoke.run, /CGO_ENABLED=0 go build -o ci-output\/tiku-ci \.\/cmd\/adapter-service\s+python3 -B scripts\/ci\/http-smoke\.py --binary ci-output\/tiku-ci --dist web\/dist /)
  const s04 = command(integrationJob, 'python3 -B scripts/ci/run-s04-main-flow.py --binary ci-output/tiku-ci --evidence ci-output/s04-main-flow')
  assert.ok(integrationJob.steps.indexOf(smoke) < integrationJob.steps.indexOf(s04))
})
test('real main startup wrapper propagates probe compiler failure without invoking Docker or a fake service', () => {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'tikuhelper-s04-runner-contract-'))
  try {
    const fakeGo = path.join(temp, 'go-failure'), binary = path.join(temp, 'synthetic-elf')
    fs.writeFileSync(fakeGo, '#!/bin/sh\nprintf "S04_COMPILE_FAILURE_FIXTURE\\n" >&2\nexit 23\n', { mode: 0o755 })
    fs.writeFileSync(binary, Buffer.from([0x7f, 0x45, 0x4c, 0x46]))
    const result = spawnSync('python3', ['-B', path.join(root, 'scripts/ci/run-s04-main-flow.py'), '--binary', binary, '--evidence', path.join(temp, 'evidence')], { cwd: root, encoding: 'utf8', timeout: 15000, env: { ...process.env, TIKU_S04_GO_BINARY: fakeGo } })
    assert.ifError(result.error); assert.equal(result.status, 23)
    assert.match(result.stderr, /S04_COMPILE_FAILURE_FIXTURE/)
    assert.doesNotMatch(result.stdout, /S04_ACTUAL_MAIN_PASS|docker/)
    assert.ok(!fs.existsSync(path.join(temp, 'evidence')), 'actual main orchestrator did not start')
  } finally {
    assert.equal(path.dirname(path.resolve(temp)), path.resolve(os.tmpdir())); assert.ok(path.basename(temp).startsWith('tikuhelper-s04-runner-contract-'))
    fs.rmSync(temp, { recursive: true, force: true })
  }
})
