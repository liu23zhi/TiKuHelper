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

test('Docker checks always run and only an explicit manual request archives the tested image', t => {
  const input = ci.on.workflow_dispatch.inputs.upload_docker_archive
  assert.equal(input.type, 'boolean')
  assert.equal(input.default, false)
  const { docker, summary } = ci.jobs
  assert.equal(docker.if, undefined)
  const build = requiredStep(docker, s => s.id === 'build', 'build Docker image')
  assert.equal(build.with.load, true)
  requiredStep(docker, s => s.env?.TIKU_DOCKER_TEST_IMAGE, 'check embedded tool')
  const smoke = requiredStep(docker, s => s.env?.TIKU_GATEWAY_TEST_IMAGE, 'test gateway')
  const archive = docker.steps.find(s => s.run?.includes('docker save'))
  const upload = docker.steps.find(s => s.id === 'upload')
  const guard = expression("github.event_name == 'workflow_dispatch' && inputs.upload_docker_archive")
  assert.ok(docker.steps.indexOf(smoke) < docker.steps.indexOf(archive))
  assert.ok(docker.steps.indexOf(archive) < docker.steps.indexOf(upload))
  assert.equal(archive.if, guard)
  assert.equal(archive['continue-on-error'], undefined)
  assert.equal(upload.if, guard)
  assert.equal(upload['continue-on-error'], true)
  assert.equal(upload.with['retention-days'], 1)
  // docker save already runs through gzip. Only this archive skips ZIP recompression.
  assert.equal(upload.with['compression-level'], 0)
  assert.equal(upload.with.path, expression('runner.temp') + '/tiku-adapter-ci.tar.gz')
  assert.equal(docker.steps.find(s => s.env?.ARCHIVE_REQUESTED).env.ARCHIVE_REQUESTED, guard)
  assert.equal(summary.steps.find(s => s.env?.DOCKER_ARCHIVE_REQUESTED).env.DOCKER_ARCHIVE_REQUESTED, guard)

  // Exercise the workflow's actual pipeline without a Docker daemon. A failed
  // save can still produce a valid gzip stream, so the shell must propagate it.
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'tiku-ci-archive-'))
  t.after(() => fs.rmSync(temp, { recursive: true, force: true }))
  const run = code => spawnSync('bash', ['-c', 'docker() { echo "$@"; return "$EXIT_CODE"; }\n' + archive.run], {
    env: { PATH: process.env.PATH, RUNNER_TEMP: temp, GITHUB_SHA: 'abcdef', EXIT_CODE: String(code) },
    cwd: temp, timeout: 5000, encoding: 'utf8',
  })
  const success = run(0)
  assert.equal(success.status, 0, success.stderr)
  const bytes = fs.readFileSync(path.join(temp, 'tiku-adapter-ci.tar.gz'))
  assert.equal(require('node:zlib').gunzipSync(bytes).toString(), 'save tiku-adapter:ci-abcdef\n')
  assert.equal(run(42).status, 42)
})

test('PR jobs and steps have Chinese display names and retain their required gates', () => {
  const hasChinese = value => /[\u3400-\u9fff]/.test(value || '')
  assert.ok(hasChinese(pr.name))
  for (const job of Object.values(pr.jobs)) {
    assert.ok(hasChinese(job.name))
    if (job !== pr.jobs.summary) assert.equal(job.if, undefined)
    for (const step of job.steps) {
      assert.ok(hasChinese(step.name))
      assert.doesNotMatch(step.run || '', /\|\|\s*true\b/)
    }
  }
})

function checkUploadWarning(upload, warning) {
  assert.ok(upload.id, upload.name)
  assert.equal(upload['continue-on-error'], true)
  // continue-on-error changes the conclusion, but preserves the raw outcome.
  assert.equal(warning?.if, expression(`!cancelled() && steps.${upload.id}.outcome == 'failure'`), upload.name)
  assert.match(warning.run, /::warning::/, upload.name)
}

function checkArtifactPolicy(flow) {
  const uploads = []
  for (const [id, job] of Object.entries(flow.jobs)) {
    assert.equal(job['continue-on-error'], undefined, id)
    for (const [index, step] of (job.steps || []).entries()) {
      if (step.uses?.startsWith('actions/upload-artifact@')) {
        uploads.push(id)
        checkUploadWarning(step, job.steps[index + 1])
      } else {
        const download = step.uses?.startsWith('actions/download-artifact@')
        assert.equal(step['continue-on-error'], download ? true : undefined, id + ': ' + step.name)
      }
    }
  }
  return uploads.sort()
}

test('only artifact transfers can fail softly and every failed upload emits a warning', () => {
  assert.deepEqual(checkArtifactPolicy(ci), ['backend', 'backend', 'docker', 'frontend', 'mariadb-integration', 'probe-windows'])
  assert.deepEqual(checkArtifactPolicy(pr), ['audit', 'backend', 'backend', 'frontend'])
  const unsafe = structuredClone(pr)
  unsafe.jobs.frontend.steps.find(s => s.run === 'npm run build')['continue-on-error'] = true
  assert.throws(() => checkArtifactPolicy(unsafe), /构建生产环境前端/)
})

test('manual publishing warns on missing build records and still requires a successful image push', () => {
  const job = workflow('docker-manual-build-push').jobs['build-and-push']
  assert.equal(job['continue-on-error'], undefined)
  requiredStep(job, s => s.uses?.startsWith('docker/build-push-action@') && s.with.push, 'push image')
  const index = job.steps.findIndex(s => s.id === 'upload_record')
  assert.ok(job.steps[index]?.uses?.startsWith('actions/upload-artifact@'))
  checkUploadWarning(job.steps[index], job.steps[index + 1])
  assert.equal(job.steps[index].with['retention-days'], 2)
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
  const { frontend } = jobs
  const upload = frontend.steps.find(s => s.uses?.startsWith('actions/upload-artifact@') && s.with.name === name)
  assert.ok(upload && !upload.if)
  assert.equal(upload.with.path, 'web/dist')
  assert.equal(upload.with['if-no-files-found'], 'error')
  const verify = requiredStep(frontend, s => s.id === 'verify_frontend', 'frontend hash')
  assert.equal(verify.env.DIST_HASH, expression("hashFiles('web/dist/**')"))
  assert.match(verify.run, /echo "dist-hash=\$DIST_HASH" >> "\$GITHUB_OUTPUT"/)
  assert.equal(frontend.outputs['dist-hash'], expression('steps.verify_frontend.outputs.dist-hash'))
  assert.equal(frontend.outputs['artifact-url'], expression('steps.' + upload.id + '.outputs.artifact-url'))
  assert.ok(frontend.steps.indexOf(verify) < frontend.steps.indexOf(upload))

  const node = requiredStep(job, s => s.uses?.startsWith('actions/setup-node@'), 'Node for fallback')
  const producerNode = frontend.steps.find(s => s.uses?.startsWith('actions/setup-node@'))
  assert.equal(node.with['node-version'], producerNode.with['node-version'])
  const download = job.steps.find(s => s.uses?.startsWith('actions/download-artifact@'))
  assert.equal(download.if, "needs.frontend.outputs.artifact-url != ''")
  assert.deepEqual(download.with, { name, path: upload.with.path })
  const ensure = command(job, 'bash scripts/ci/ensure-frontend.sh')
  assert.deepEqual(ensure.env, {
    DOWNLOAD_OUTCOME: expression('steps.' + download.id + '.outcome'),
    EXPECTED_HASH: expression('needs.frontend.outputs.dist-hash'),
    DOWNLOADED_HASH: verify.env.DIST_HASH,
  })
  const embed = command(job, './scripts/prepare-web-dist.ps1 -SkipBuild -Json')
  assert.equal(embed.shell, 'pwsh')
  const build = job.steps.findIndex(s => /\bgo (build|test|vet)\b/.test(s.run || ''))
  const order = [node, download, ensure, embed].map(step => job.steps.indexOf(step))
  assert.ok(order.every((index, i) => index < (order[i + 1] ?? build)))
}

test('Go jobs reuse their own frontend build or rebuild before embedding and compiling', () => {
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
  const install = command(pr.jobs.backend, 'npm ci --prefix web')
  const ensure = command(pr.jobs.backend, 'bash scripts/ci/ensure-frontend.sh')
  assert.ok(pr.jobs.backend.steps.indexOf(install) < pr.jobs.backend.steps.indexOf(ensure))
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
  assert.equal(evidence.if, expression("!cancelled() && steps." + s04.id + ".outcome == 'failure'"))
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
function runSummary(t, flow, event, results, artifactUrl = 'fixture') {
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
    env[name] = name.endsWith('_ARTIFACT_URL') ? artifactUrl : 'fixture'
    if (id) env[name] = results[id] ?? 'success'
  }
  const result = spawnSync('bash', ['-eo', 'pipefail', '-c', step.run], {
    env, cwd: temp, timeout: 5000, encoding: 'utf8',
  })
  assert.ifError(result.error)
  assert.equal(result.signal, null)
  assert.ok(fs.readFileSync(env.GITHUB_STEP_SUMMARY, 'utf8').trim(), result.stderr)
  return result.status
}

test('missing artifact URLs do not change whether actual checks pass', t => {
  for (const flow of [pr, ci]) {
    assert.equal(runSummary(t, flow, 'pull_request', {}, ''), 0)
    assert.notEqual(runSummary(t, flow, 'pull_request', { frontend: 'failure' }, ''), 0)
  }
})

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

test('routine CI skips binary uploads while keeping validation mandatory and retention short', () => {
  const input = ci.on.workflow_dispatch.inputs.upload_binaries
  assert.equal(input.type, 'boolean')
  assert.equal(input.default, true)
  const guard = expression("github.event_name == 'workflow_dispatch' && inputs.upload_binaries")
  assert.equal(checkSummary(ci).env.BINARIES_REQUESTED, guard)
  const mariaLog = ci.jobs['mariadb-integration'].steps.find(s => s.id === 'upload')
  assert.equal(mariaLog.if, 'failure()')
  requiredStep(ci.jobs.backend, s => s.run?.includes('TestScriptCrashWeakNetworkImmediateRestart'), 'weak network recovery')
  requiredStep(ci.jobs.docker, s => s.run?.includes('USEREXAM_TOOL_PATH'), 'docker tool check')
  requiredStep(ci.jobs.docker, s => s.run?.includes('deployment-nginx.test.mjs'), 'docker gateway check')
  requiredStep(ci.jobs.backend, s => s.run?.includes('dist/tiku-adapter'), 'backend binary build')
  requiredStep(ci.jobs['probe-windows'], s => s.run?.includes('.\\build-exe.ps1') && !s.run?.includes('-ProbeOnly'), 'exe build')
  const backendUpload = ci.jobs.backend.steps.find(s => s.with?.name?.startsWith('后端构建产物-'))
  const exeUpload = ci.jobs['probe-windows'].steps.find(s => s.with?.name?.startsWith('userexam-crypto-exe-'))
  for (const step of [backendUpload, exeUpload]) {
    assert.ok(step)
    assert.equal(step.if, guard)
  }

  for (const flow of [ci, pr]) {
    for (const [jobId, job] of Object.entries(flow.jobs)) {
      for (const step of job.steps || []) {
        if (!step.uses?.startsWith('actions/upload-artifact@')) continue
        if (jobId !== 'docker') assert.equal(step.with['compression-level'], undefined)
        const days = Number(step.with?.['retention-days'])
        assert.ok(Number.isInteger(days) && days >= 1 && days <= 2, `${jobId}/${step.with?.name}: retention-days=${days}`)
      }
    }
  }
})
