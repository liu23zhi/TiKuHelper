const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { spawnSync } = require('node:child_process')
const { root, workflow, requiredStep, command } = require('./workflow-contract.cjs')

const pr = workflow()
const ci = workflow('ci')
const fallback = "github.event_name != 'pull_request' || github.base_ref != 'main'"
const commands = job => job.steps.map(step => step.run || '').join('\n')
const expression = value => '$' + '{{ ' + value + ' }}'

test('main PRs call the local PR workflow exactly once, other PRs and manual runs retain checks', () => {
  assert.deepEqual(Object.keys(pr.on).sort(), ['pull_request', 'workflow_call', 'workflow_dispatch'])
  assert.deepEqual(pr.on.pull_request, { 'branches-ignore': ['main'] })
  assert.deepEqual(ci.on.pull_request, { branches: ['main'] })
  assert.deepEqual(ci.on.push, { branches: ['main'] })
  assert.ok(Object.hasOwn(ci.on, 'workflow_dispatch'))
  const call = ci.jobs['pr-checks']
  assert.equal(call.uses, './.github/workflows/pr-checks.yml')
  assert.equal(call.if, "github.event_name == 'pull_request'")
  assert.equal(call.needs, undefined)
  assert.equal(call.secrets, undefined)
  assert.notEqual(ci.concurrency.group, pr.concurrency.group)
})

test('validation workflows stay read-only and cannot publish images', () => {
  for (const flow of [pr, ci]) {
    assert.equal(flow.permissions.contents, 'read')
    for (const entry of [flow, ...Object.values(flow.jobs)]) {
      assert.ok(Object.values(entry.permissions || {}).every(v => v === 'read' || v === 'none'))
    }
    const source = JSON.stringify(flow)
    for (const forbidden of ['secrets.', 'pull_request_target', 'docker/login-action', 'docker push', 'docker login']) {
      assert.ok(!source.includes(forbidden), forbidden)
    }
    assert.doesNotMatch(source, /docker\s+(?:push|login)\b/)
  }
  assert.doesNotMatch(JSON.stringify(pr), /docker\/build-push-action|"push":true/)
})

test('PR jobs and steps have Chinese display names and required jobs cannot ignore errors', () => {
  const hasChinese = value => /[\u3400-\u9fff]/.test(value || '')
  assert.ok(hasChinese(pr.name))
  for (const job of Object.values(pr.jobs)) {
    assert.ok(hasChinese(job.name))
    assert.equal(job['continue-on-error'], undefined)
    if (job !== pr.jobs.summary) assert.equal(job.if, undefined)
    for (const step of job.steps) {
      assert.ok(hasChinese(step.name))
      assert.equal(step['continue-on-error'], undefined)
      assert.doesNotMatch(step.run || '', /\|\|\s*true\b/)
    }
  }
})

test('independent Node 22 jobs use locked installs and retain build, lint, unit and CI checks', () => {
  for (const id of ['frontend', 'web-checks', 'components']) {
    const job = pr.jobs[id]
    assert.equal(job.needs, undefined)
    assert.equal(job.defaults.run['working-directory'], 'web')
    assert.ok(job.steps.some(s => s.with?.['node-version'] === '22.23.1'))
    command(job, 'npm ci')
  }
  const { frontend, 'web-checks': checks } = pr.jobs
  for (const text of ['npm run build', 'npm run check:bundle']) command(frontend, text)
  for (const text of ['node --test ../scripts/ci/*.test.cjs', 'node --test ../scripts/prepare-web-dist.test.mjs',
    'npm run lint -- --no-fix', 'npm run test:security', 'npm run test:unit', 'npm run check:sfc']) command(checks, text)
})

function checkComponents(job) {
  assert.equal(job.strategy['fail-fast'], false)
  assert.deepEqual(job.strategy.matrix, { shard: ['1/2', '2/2'] })
  const step = command(job, 'node --test --test-shard="$SHARD" tests/components/*.test.cjs')
  assert.equal(step.env.SHARD, expression('matrix.shard'))
  const pkg = JSON.parse(fs.readFileSync(path.join(root, 'web/package.json'), 'utf8'))
  assert.equal(step.run.replace(' --test-shard="$SHARD"', ''), pkg.scripts['test:components'])
}

function checkRace(job) {
  assert.equal(job['timeout-minutes'], 25)
  assert.equal(job.strategy['fail-fast'], false)
  assert.equal(job.strategy['max-parallel'], 3)
  const { matrix } = job.strategy
  assert.deepEqual(Object.keys(matrix), ['include'])
  assert.equal(matrix.include.length, 3)
  const packages = matrix.include.flatMap(row => row.packages.trim().split(/\s+/))
  assert.deepEqual(packages.sort(), ['./internal/api', './internal/controller', './internal/search', './internal/service'])
  const step = command(job, 'go test -short -race -p 1 -count=1 -timeout=20m $PACKAGES')
  assert.equal(step.env.PACKAGES, expression('matrix.packages'))
}

test('component and race matrices cover the full test sets exactly once', () => {
  checkComponents(pr.jobs.components)
  checkRace(pr.jobs.race)
  const components = structuredClone(pr.jobs.components)
  components.strategy.matrix.shard[1] = '1/2'
  assert.throws(() => checkComponents(components))
  const race = structuredClone(pr.jobs.race)
  race.strategy.matrix.include[0].packages = ''
  assert.throws(() => checkRace(race))
})

function checkEmbeddedBuild(jobs, id, name) {
  const job = jobs[id]
  assert.deepEqual([job.needs].flat(), ['frontend'])
  const upload = requiredStep(jobs.frontend, s => s.uses?.startsWith('actions/upload-artifact@') && s.with.name === name, name)
  assert.equal(upload.with.path, 'web/dist')
  assert.equal(upload.with['if-no-files-found'], 'error')
  const download = requiredStep(job, s => s.uses?.startsWith('actions/download-artifact@'), 'download frontend')
  assert.equal(download.with.name, name)
  assert.equal(download.with.path, upload.with.path)
  assert.equal(download.with['run-id'], undefined)
  const embed = command(job, './scripts/prepare-web-dist.ps1 -SkipBuild -Json')
  assert.equal(embed.shell, 'pwsh')
  const build = job.steps.findIndex(s => /\bgo (build|test|vet)\b/.test(s.run || ''))
  assert.ok(job.steps.indexOf(download) < job.steps.indexOf(embed) && job.steps.indexOf(embed) < build)
}

test('Go jobs download, embed and test their own frontend build before compiling', () => {
  for (const id of ['backend', 'race']) {
    checkEmbeddedBuild(pr.jobs, id, 'frontend-dist')
    assert.ok(pr.jobs[id].steps.some(s => /^actions\/setup-go@[a-f0-9]{40}$/.test(s.uses)))
  }
  for (const id of ['backend', 'release-build']) {
    checkEmbeddedBuild(ci.jobs, id, '前端构建产物-' + expression('github.sha'))
  }
  const jobs = structuredClone(pr.jobs)
  jobs.race.steps.find(s => s.uses?.startsWith('actions/download-artifact@')).with.name = 'different-build'
  assert.throws(() => checkEmbeddedBuild(jobs, 'race', 'frontend-dist'))
})

test('main retains Node 26 checks, all eight compile targets and the PostgreSQL flow', () => {
  const { frontend, 'web-checks': checks, 'release-build': release, 'database-matrix': databases } = ci.jobs
  for (const job of [frontend, checks]) {
    assert.equal(job.needs, undefined)
    assert.equal(job.defaults.run['working-directory'], 'web')
    assert.ok(job.steps.some(s => s.with?.['node-version'] === '26.x'))
    command(job, 'npm ci')
  }
  command(frontend, 'npm run build')
  command(checks, 'node --test "src/utils/*.test.mjs" "../test/*.test.mjs"')
  command(checks, 'node scripts/check-sfc.cjs')
  command(checks, 'npm run lint -- --no-fix')
  const targets = release.strategy.matrix.include.map(({ goos, goarch }) => goos + '/' + goarch)
  assert.deepEqual(targets.sort(), ['darwin/amd64', 'darwin/arm64', 'linux/386', 'linux/amd64',
    'linux/arm', 'linux/arm64', 'windows/amd64', 'windows/arm64'])
  const db = requiredStep(databases, step => step.run?.includes('TestPostgresHTTPAuthFlow'), 'PostgreSQL HTTP flow')
  assert.ok(db.run.includes('export TIKU_TEST_POSTGRES_DSN="$MATRIX_POSTGRES_DSN"'))
  assert.ok(db.run.includes("go test -count=1 -v ./internal/service -run '^TestPostgres'"))
  for (const check of ['TestPostgresHTTPAuthFlow', 'TestPostgresCaptchaTokenConsumption']) {
    assert.ok(db.run.includes("grep -q '^--- PASS: " + check + " '"), check)
  }
})

test('ordinary Go checks run in the caller for main PRs and in the standalone job otherwise', () => {
  const { backend } = pr.jobs
  const ordinary = ['go build ./...', 'go vet ./...', 'go test -short -p 1 ./... -count=1']
  const fallbackStep = backend.steps.find(s => s.if === fallback)
  assert.ok(fallbackStep)
  assert.equal(ci.jobs.backend.if, undefined)
  for (const check of ordinary) {
    assert.ok(fallbackStep.run.split('\n').some(line => line.trim() === check), check)
    requiredStep(ci.jobs.backend, s => s.run?.includes(check), check)
  }
  assert.ok(commands(ci.jobs.backend).includes('-covermode=atomic -coverprofile=coverage.out'))
  command(backend, "python3 -B -m unittest discover -s scripts/ci -p '*_test.py'")
  assert.ok(backend.steps.some(s => s.uses === 'actions/setup-node@949feb2413d6458794dcd2491c4babbbce0c15c1' && s.with['node-version'] === '22.23.1'))
})

test('backend creates output directories and retains only HTTP and structured S04 evidence', () => {
  const { steps } = pr.jobs.backend
  const smoke = steps.find(s => s.run?.includes('scripts/ci/http-smoke.py'))
  assert.match(smoke.run, /mkdir -p ci-output\n[^]*> ci-output\/http-smoke\.json/)
  const uploads = steps.filter(s => s.uses?.startsWith('actions/upload-artifact@'))
  assert.equal(uploads.find(s => s.with.name === 'http-smoke-evidence').with.path, 'ci-output/http-smoke.json')
  const s04 = steps.find(s => s.run?.includes('scripts/ci/run-s04-main-flow.py'))
  const evidence = uploads.find(s => s.with.name === 's04-main-flow-evidence')
  assert.ok(evidence.if.includes('steps.' + s04.id + ".outcome == 'failure'"))
  assert.deepEqual(evidence.with.path.trim().split(/\r?\n/), [
    'ci-output/s04-main-flow/LATEST.json',
    'ci-output/s04-main-flow/attempt-*/RESULT.json',
    'ci-output/s04-main-flow/attempt-*/*/RESULT.json',
  ])
})

test('dependency audit checks both npm statuses and keeps both reports', () => {
  const job = pr.jobs.audit, cmd = commands(job)
  assert.match(cmd, /npm audit --json --omit=dev .*npm-audit-production\.json \|\| prod_status=\$\?/)
  assert.match(cmd, /npm audit --json --include=dev .*npm-audit\.json \|\| full_status=\$\?/)
  assert.ok(cmd.includes('node ../scripts/ci/check-audit.cjs'))
  assert.ok(cmd.includes('--production ../ci-output/npm-audit-production.json "$prod_status"'))
  assert.ok(cmd.includes('--full ../ci-output/npm-audit.json "$full_status"'))
  assert.ok(cmd.includes('--policy ../scripts/ci/audit-policy.json'))
  const upload = job.steps.find(s => s.with?.name === 'dependency-audit')
  assert.equal(upload.if, 'always()')
  assert.deepEqual(upload.with.path.trim().split(/\r?\n/).sort(), ['ci-output/npm-audit-production.json', 'ci-output/npm-audit.json'])
})

function checkSummary(flow) {
  const { summary } = flow.jobs
  assert.deepEqual([...summary.needs].sort(), Object.keys(flow.jobs).filter(id => id !== 'summary').sort())
  assert.equal(summary.if, 'always()')
  const step = requiredStep(summary, s => s.run?.includes('GITHUB_STEP_SUMMARY'), 'summary')
  for (const id of summary.needs) {
    assert.ok(Object.values(step.env).includes(expression('needs.' + id + '.result')), id)
  }
  return step
}

test('both summaries include all required jobs and PR evidence links trace back to the uploads', () => {
  checkSummary(ci)
  const step = checkSummary(pr)
  for (const [jobId, artifact] of [['frontend', 'frontend-dist'], ['backend', 'http-smoke-evidence'],
    ['backend', 's04-main-flow-evidence'], ['audit', 'dependency-audit']]) {
    const job = pr.jobs[jobId]
    const upload = job.steps.find(s => s.uses?.startsWith('actions/upload-artifact@') && s.with.name === artifact)
    assert.ok(upload?.id, artifact)
    const output = Object.keys(job.outputs).find(key => job.outputs[key] === expression('steps.' + upload.id + '.outputs.artifact-url'))
    assert.ok(output, artifact)
    assert.ok(Object.values(step.env).includes(expression('needs.' + jobId + '.outputs.' + output)), artifact)
  }
})

// Exercise the actual shell with isolated, synthetic Actions inputs. A green
// summary must never hide a failed, cancelled or unexpectedly skipped job.
function runSummary(t, flow, event, results) {
  const step = checkSummary(flow)
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'tiku-ci-summary-'))
  t.after(() => fs.rmSync(temp, { recursive: true, force: true }))
  const env = {
    PATH: process.env.PATH,
    GITHUB_EVENT_NAME: event, GITHUB_STEP_SUMMARY: path.join(temp, 'summary.md'),
    GITHUB_SERVER_URL: 'https://example.invalid', GITHUB_REPOSITORY: 'test/repo',
    GITHUB_RUN_ID: '1', GITHUB_SHA: 'deadbeef',
  }
  for (const [name, binding] of Object.entries(step.env)) {
    const id = binding.match(/needs\.([\w-]+)\.result/)?.[1]
    env[name] = id ? (results[id] ?? 'success') : 'fixture'
  }
  const result = spawnSync('bash', ['-eo', 'pipefail', '-c', step.run], {
    env, cwd: temp, timeout: 5000, encoding: 'utf8',
  })
  assert.ifError(result.error)
  assert.equal(result.signal, null)
  assert.ok(fs.readFileSync(env.GITHUB_STEP_SUMMARY, 'utf8').trim(), result.stderr)
  return result.status
}

test('PR and main summaries reject unsuccessful or missing gates, allowing PR omission only outside PRs', t => {
  for (const flow of [pr, ci]) {
    assert.equal(runSummary(t, flow, 'pull_request', {}), 0)
    for (const id of flow.jobs.summary.needs) {
      assert.notEqual(runSummary(t, flow, 'pull_request', { [id]: 'failure' }), 0, id)
    }
    for (const status of ['cancelled', 'skipped', '']) {
      assert.notEqual(runSummary(t, flow, 'pull_request', { backend: status }), 0, status)
    }
  }
  assert.notEqual(runSummary(t, ci, 'pull_request', { 'pr-checks': 'skipped' }), 0)
  for (const event of ['push', 'workflow_dispatch']) {
    assert.equal(runSummary(t, ci, event, { 'pr-checks': 'skipped' }), 0)
  }
})

test('routine CI skips heavy Docker/binary uploads while keeping validation mandatory and retention short', () => {
  const inputs = ci.on.workflow_dispatch?.inputs || {}
  assert.equal(inputs.upload_docker_archive?.default, false)
  assert.equal(inputs.upload_binaries?.default, true)

  const dockerBuild = requiredStep(ci.jobs.docker, s => s.uses?.startsWith('docker/build-push-action@'), 'docker build')
  const dockerTool = requiredStep(ci.jobs.docker, s => s.run?.includes('USEREXAM_TOOL_PATH'), 'docker tool check')
  const dockerGateway = requiredStep(ci.jobs.docker, s => s.run?.includes('deployment-nginx.test.mjs'), 'docker gateway check')
  for (const step of [dockerBuild, dockerTool, dockerGateway]) {
    assert.equal(step.if, undefined, step.name)
  }
  const dockerSave = ci.jobs.docker.steps.find(s => s.run?.includes('docker save'))
  const dockerUpload = ci.jobs.docker.steps.find(s => s.uses?.startsWith('actions/upload-artifact@'))
  for (const step of [dockerSave, dockerUpload]) {
    assert.ok(step)
    assert.match(step.if || '', /github\.event_name == 'workflow_dispatch'/)
    assert.match(step.if || '', /inputs\.upload_docker_archive/)
  }
  assert.equal(dockerUpload.with['compression-level'], undefined)

  requiredStep(ci.jobs.backend, s => s.run?.includes('dist/tiku-adapter'), 'backend binary build')
  requiredStep(ci.jobs['probe-windows'], s => s.run?.includes('.\\build-exe.ps1') && !s.run?.includes('-ProbeOnly'), 'exe build')
  const backendUpload = ci.jobs.backend.steps.find(s => s.with?.name?.startsWith('后端构建产物-'))
  const exeUpload = ci.jobs['probe-windows'].steps.find(s => s.with?.name?.startsWith('userexam-crypto-exe-'))
  for (const step of [backendUpload, exeUpload]) {
    assert.ok(step)
    assert.match(step.if || '', /github\.event_name == 'workflow_dispatch'/)
    assert.match(step.if || '', /inputs\.upload_binaries/)
    assert.equal(step.with['compression-level'], undefined)
  }

  for (const flow of [ci, pr]) {
    for (const [jobId, job] of Object.entries(flow.jobs)) {
      for (const step of job.steps || []) {
        if (!step.uses?.startsWith('actions/upload-artifact@')) continue
        const days = Number(step.with?.['retention-days'])
        assert.ok(Number.isInteger(days) && days >= 1 && days <= 2, `${jobId}/${step.with?.name}: retention-days=${days}`)
      }
    }
  }
})
