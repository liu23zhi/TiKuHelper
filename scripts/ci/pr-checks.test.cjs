const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { spawnSync } = require('node:child_process')
const { root, workflow, requiredStep, command } = require('./workflow-contract.cjs')

const ci = workflow('ci')
const commands = job => job.steps.map(step => step.run || '').join('\n')
const expression = value => '$' + '{{ ' + value + ' }}'

test('all former PR checks are merged unconditionally into daily CI with no separate pr-checks workflow', () => {
  assert.equal(fs.existsSync(path.join(root, '.github/workflows/pr-checks.yml')), false)
  assert.equal(ci.jobs['pr-checks'], undefined)
  assert.deepEqual(Object.keys(ci.on).sort(), ['pull_request', 'push', 'workflow_dispatch'])
  assert.deepEqual(ci.on.push, { branches: ['main'] })
  assert.equal(ci.on.pull_request, null)
  for (const [id, job] of Object.entries(ci.jobs)) {
    if (id !== 'summary') assert.equal(job.if, undefined, `${id} must run unconditionally on push, PR and manual dispatch`)
  }
  assert.equal(ci.env.NODE_PATH, expression('github.workspace') + '/web/node_modules')
  assert.equal(ci.env.PYTHONDONTWRITEBYTECODE, '1')
})

test('validation workflow stays read-only and cannot publish images', () => {
  assert.equal(ci.permissions.contents, 'read')
  for (const entry of [ci, ...Object.values(ci.jobs)]) {
    assert.ok(Object.values(entry.permissions || {}).every(v => v === 'read' || v === 'none'))
  }
  const source = JSON.stringify(ci)
  for (const forbidden of ['secrets.', 'pull_request_target', 'docker/login-action', 'docker push', 'docker login']) {
    assert.ok(!source.includes(forbidden), forbidden)
  }
  assert.doesNotMatch(source, /docker\s+(?:push|login)\b/)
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

test('all workflows, jobs and steps have Chinese display names and merged jobs retain their required gates', () => {
  const hasChinese = value => /[\u3400-\u9fff]/.test(value || '')
  for (const wf of [ci, workflow('docker-manual-build-push')]) {
    assert.ok(hasChinese(wf.name), wf.name)
    for (const [id, job] of Object.entries(wf.jobs)) {
      assert.ok(hasChinese(job.name), `${wf.name}/${id}`)
      for (const step of job.steps || []) {
        assert.ok(hasChinese(step.name), `${wf.name}/${id}: ${step.name || step.uses || step.run}`)
      }
    }
  }
  for (const id of ['frontend', 'web-checks', 'web-components', 'go-race', 'service-integration', 'dependency-audit', 'ch552-firmware', 'summary']) {
    const job = ci.jobs[id]
    assert.ok(job, id)
    if (id !== 'summary') assert.equal(job.if, undefined, id)
    for (const step of job.steps) {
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
  assert.deepEqual(checkArtifactPolicy(ci), [
    'backend', 'backend', 'dependency-audit', 'docker', 'frontend',
    'mariadb-integration', 'probe-windows', 'service-integration', 'service-integration',
  ])
  const unsafe = structuredClone(ci)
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

test('independent Node 26 frontend jobs use locked installs and retain build, bundle, lint, security, unit and CI checks', () => {
  for (const id of ['frontend', 'web-checks', 'web-components']) {
    const job = ci.jobs[id]
    assert.equal(job.needs, undefined, id)
    assert.equal(job.defaults.run['working-directory'], 'web', id)
    assert.ok(job.steps.some(s => s.with?.['node-version'] === '26.x'), id)
    command(job, 'npm ci')
  }
  const { frontend, 'web-checks': checks } = ci.jobs
  for (const text of ['npm run build', 'npm run check:bundle']) command(frontend, text)
  for (const text of [
    'node --test ../scripts/ci/*.test.cjs',
    'node --test ../scripts/prepare-web-dist.test.mjs',
    'npm run lint -- --no-fix',
    'npm run test:security',
    'node --test "src/utils/*.test.mjs" "../test/*.test.mjs"',
    'npm run check:sfc',
  ]) command(checks, text)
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
  checkComponents(ci.jobs['web-components'])
  checkRace(ci.jobs['go-race'])
  const components = structuredClone(ci.jobs['web-components'])
  components.strategy.matrix.shard[1] = '1/2'
  assert.throws(() => checkComponents(components))
  const race = structuredClone(ci.jobs['go-race'])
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

test('all Go consumer jobs reuse the single frontend build or rebuild before embedding and compiling', () => {
  const artifactName = '前端构建产物-' + expression('github.sha')
  for (const id of ['backend', 'release-build', 'go-race', 'service-integration']) {
    checkEmbeddedBuild(ci.jobs, id, artifactName)
  }
  const jobs = structuredClone(ci.jobs)
  jobs['go-race'].steps.find(s => s.uses?.startsWith('actions/download-artifact@')).with.name = 'different-build'
  assert.throws(() => checkEmbeddedBuild(jobs, 'go-race', artifactName))
  const install = command(ci.jobs['service-integration'], 'npm ci --prefix web')
  const ensure = command(ci.jobs['service-integration'], 'bash scripts/ci/ensure-frontend.sh')
  assert.ok(ci.jobs['service-integration'].steps.indexOf(install) < ci.jobs['service-integration'].steps.indexOf(ensure))
})

test('daily CI retains all eight compile targets, ordinary Go checks and the PostgreSQL flow', () => {
  const { backend, 'service-integration': integration, 'release-build': release, 'database-matrix': databases } = ci.jobs
  for (const check of ['go build ./...', 'go vet ./...', 'go test -short -p 1 ./... -count=1']) {
    requiredStep(backend, s => s.run?.includes(check), check)
  }
  assert.ok(commands(backend).includes('-covermode=atomic -coverprofile=coverage.out'))
  command(integration, "python3 -B -m unittest discover -s scripts/ci -p '*_test.py'")

  const targets = release.strategy.matrix.include.map(({ goos, goarch }) => goos + '/' + goarch)
  assert.deepEqual(targets.sort(), [
    'darwin/amd64', 'darwin/arm64', 'linux/386', 'linux/amd64',
    'linux/arm', 'linux/arm64', 'windows/amd64', 'windows/arm64',
  ])
  const db = requiredStep(databases, step => step.run?.includes('TestPostgresHTTPAuthFlow'), 'PostgreSQL HTTP flow')
  assert.ok(db.run.includes('export TIKU_TEST_POSTGRES_DSN="$MATRIX_POSTGRES_DSN"'))
  assert.ok(db.run.includes("go test -count=1 -v ./internal/service -run '^TestPostgres'"))
  for (const check of ['TestPostgresHTTPAuthFlow', 'TestPostgresCaptchaTokenConsumption']) {
    assert.ok(db.run.includes("grep -q '^--- PASS: " + check + " '"), check)
  }
})

test('service-integration creates output directories and retains only HTTP and structured S04 evidence', () => {
  const { steps } = ci.jobs['service-integration']
  const smoke = steps.find(s => s.run?.includes('scripts/ci/http-smoke.py'))
  assert.match(smoke.run, /mkdir -p ci-output\n[^]*> ci-output\/http-smoke\.json/)
  const uploads = steps.filter(s => s.uses?.startsWith('actions/upload-artifact@'))
  assert.equal(uploads.find(s => s.with.name.startsWith('http-smoke-evidence-')).with.path, 'ci-output/http-smoke.json')
  const s04 = steps.find(s => s.run?.includes('scripts/ci/run-s04-main-flow.py'))
  const evidence = uploads.find(s => s.with.name.startsWith('s04-main-flow-evidence-'))
  assert.equal(evidence.if, expression('!cancelled() && steps.' + s04.id + ".outcome == 'failure'"))
  assert.deepEqual(evidence.with.path.trim().split(/\r?\n/), [
    'ci-output/s04-main-flow/LATEST.json',
    'ci-output/s04-main-flow/attempt-*/RESULT.json',
    'ci-output/s04-main-flow/attempt-*/*/RESULT.json',
  ])
})

test('dependency audit checks both npm statuses and keeps both reports', () => {
  const job = ci.jobs['dependency-audit'], cmd = commands(job)
  assert.match(cmd, /npm audit --json --omit=dev .*npm-audit-production\.json \|\| prod_status=\$\?/)
  assert.match(cmd, /npm audit --json --include=dev .*npm-audit\.json \|\| full_status=\$\?/)
  assert.ok(cmd.includes('node ../scripts/ci/check-audit.cjs'))
  assert.ok(cmd.includes('--production ../ci-output/npm-audit-production.json "$prod_status"'))
  assert.ok(cmd.includes('--full ../ci-output/npm-audit.json "$full_status"'))
  assert.ok(cmd.includes('--policy ../scripts/ci/audit-policy.json'))
  const upload = job.steps.find(s => s.with?.name?.startsWith('dependency-audit-'))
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

test('summary includes all required jobs and traces every report link back to its upload', () => {
  const step = checkSummary(ci)
  for (const [jobId, prefix] of [
    ['frontend', '前端构建产物-'],
    ['backend', '后端构建产物-'],
    ['docker', 'Docker 镜像构建产物-'],
    ['service-integration', 'http-smoke-evidence-'],
    ['service-integration', 's04-main-flow-evidence-'],
    ['dependency-audit', 'dependency-audit-'],
  ]) {
    const job = ci.jobs[jobId]
    const upload = job.steps.find(s => s.uses?.startsWith('actions/upload-artifact@') && s.with.name.startsWith(prefix))
    assert.ok(upload?.id, prefix)
    const output = Object.keys(job.outputs).find(key => job.outputs[key] === expression('steps.' + upload.id + '.outputs.artifact-url'))
    assert.ok(output, prefix)
    assert.ok(Object.values(step.env).includes(expression('needs.' + jobId + '.outputs.' + output)), prefix)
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
  for (const event of ['push', 'pull_request', 'workflow_dispatch']) {
    assert.equal(runSummary(t, ci, event, {}, ''), 0, event)
    assert.notEqual(runSummary(t, ci, event, { frontend: 'failure' }, ''), 0, event)
  }
})

test('summary rejects any unsuccessful, cancelled or skipped job across push, pull_request and workflow_dispatch', t => {
  for (const event of ['push', 'pull_request', 'workflow_dispatch']) {
    assert.equal(runSummary(t, ci, event, {}), 0, event)
    for (const id of ci.jobs.summary.needs) {
      assert.notEqual(runSummary(t, ci, event, { [id]: 'failure' }), 0, `${event}/${id}`)
      assert.notEqual(runSummary(t, ci, event, { [id]: 'skipped' }), 0, `${event}/${id}`)
    }
    for (const status of ['cancelled', 'skipped', '']) {
      assert.notEqual(runSummary(t, ci, event, { backend: status }), 0, `${event}/${status}`)
    }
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
  requiredStep(ci.jobs['ch552-firmware'], s => s.run?.includes('tools/verify.py'), 'ch552 firmware verify')
  requiredStep(ci.jobs['ch552-firmware'], s => s.run?.includes('tools/test_auto_version.py'), 'ch552 auto-version test')
  requiredStep(ci.jobs['ch552-firmware'], s => s.run?.includes('test_bootstrap_host.c'), 'bootstrap host test')
  requiredStep(ci.jobs['probe-windows'], s => s.run?.includes('.\\build-exe.ps1') && !s.run?.includes('-ProbeOnly'), 'exe build')
  const backendUpload = ci.jobs.backend.steps.find(s => s.with?.name?.startsWith('后端构建产物-'))
  const exeUpload = ci.jobs['probe-windows'].steps.find(s => s.with?.name?.startsWith('userexam-crypto-exe-'))
  for (const step of [backendUpload, exeUpload]) {
    assert.ok(step)
    assert.equal(step.if, guard)
  }

  for (const [jobId, job] of Object.entries(ci.jobs)) {
    for (const step of job.steps || []) {
      if (!step.uses?.startsWith('actions/upload-artifact@')) continue
      if (jobId !== 'docker') assert.equal(step.with['compression-level'], undefined)
      const days = Number(step.with?.['retention-days'])
      assert.ok(Number.isInteger(days) && days >= 1 && days <= 2, `${jobId}/${step.with?.name}: retention-days=${days}`)
    }
  }
})
