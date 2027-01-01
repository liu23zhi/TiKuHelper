const { test } = require('node:test')
const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const fs = require('node:fs')
const path = require('node:path')
const { root, workflow, requiredStep, command } = require('./workflow-contract.cjs')
const revision = require('../../web/scripts/source-revision.cjs')

test('local web builds use this checkout and archive builds accept only a full commit', () => {
  const sha = execFileSync('git', ['-C', root, 'rev-parse', 'HEAD'], { encoding: 'utf8' }).trim()
  assert.equal(revision(root, ''), sha)
  // A source export under an unrelated checkout must not borrow its parent revision.
  const archive = path.join(root, 'web')
  assert.equal(revision(archive, ''), '')
  for (const value of ['development', '01234567', 'g'.repeat(40), 'a'.repeat(41)]) {
    assert.equal(revision(archive, value), '')
  }
  for (const len of [40, 64]) assert.equal(revision(archive, 'f'.repeat(len)), 'f'.repeat(len))
})

test('unified CI web builder and both image builders carry the exact Actions revision', () => {
  const sha = '$' + '{{ github.sha }}'
  assert.equal(fs.existsSync(path.join(root, '.github/workflows/pr-checks.yml')), false)
  const { frontend } = workflow('ci').jobs
  const build = command(frontend, 'npm run build')
  assert.equal(build.env.VUE_APP_SOURCE_REVISION, sha)
  const verify = requiredStep(frontend, s => s.run?.includes('source-revision') && s.run.includes('$GITHUB_SHA'), 'built revision')
  assert.ok(frontend.steps.indexOf(verify) > frontend.steps.indexOf(build))
  for (const name of ['ci', 'docker-manual-build-push']) {
    const steps = Object.values(workflow(name).jobs).flatMap(job => job.steps || [])
    const imageBuild = requiredStep({ steps }, s => s.uses?.startsWith('docker/build-push-action@'), 'image build')
    assert.ok(imageBuild.with['build-args'].trim().split('\n').includes('VUE_APP_SOURCE_REVISION=' + sha))
  }
  const smoke = requiredStep(workflow('ci').jobs.docker, s => s.env?.TIKU_GATEWAY_TEST_IMAGE, 'gateway test')
  assert.equal(smoke.env.TIKU_GATEWAY_TEST_REVISION, sha)
  assert.match(fs.readFileSync(path.join(root, '.dockerignore'), 'utf8'), /^\.git$/m)
})
