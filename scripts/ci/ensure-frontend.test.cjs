const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { spawnSync } = require('node:child_process')

const root = process.env.TIKU_PROJECT_ROOT || path.resolve(__dirname, '../..')
const script = 'scripts/ci/ensure-frontend.sh'
const sha = 'a'.repeat(40)
const hash = 'b'.repeat(64)
const html = `<title>题库</title><meta name="source-revision" content="${sha}"><div id="app"></div>`
const outdated = html.replace(sha, 'c'.repeat(40))

function exercise(t, { outcome = 'success', expected = hash, downloaded = hash, entry = html, installed = false, fail = '' } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'tiku-ci-frontend-'))
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }))
  fs.mkdirSync(path.dirname(path.join(dir, script)), { recursive: true })
  fs.copyFileSync(path.join(root, script), path.join(dir, script))
  const dist = path.join(dir, 'web/dist')
  fs.mkdirSync(dist, { recursive: true })
  fs.writeFileSync(path.join(dist, 'downloaded.js'), 'downloaded')
  if (entry) fs.writeFileSync(path.join(dist, 'index.html'), entry)
  if (installed) fs.mkdirSync(path.join(dir, 'web/node_modules'))

  // 不访问 npm 仓库，用真实的文件和退出状态检查安装、清理和重建顺序。
  fs.writeFileSync(path.join(dir, 'npm'), `#!/bin/sh
set -eu
printf '%s\\n' "$*" >> ../calls
case "$*" in
  ci)
    [ '${fail}' != install ] || exit 23
    mkdir node_modules ;;
  'run build')
    test -d node_modules
    test ! -e dist/downloaded.js
    test "$VUE_APP_SOURCE_REVISION" = "$GITHUB_SHA"
    [ '${fail}' != build ] || exit 24
    [ '${fail}' != empty ] || exit 0
    mkdir -p dist
    echo '${fail === 'revision' ? outdated : html}' > dist/index.html ;;
  *) exit 25 ;;
esac
`, { mode: 0o700 })
  const result = spawnSync('bash', [script], {
    cwd: dir, encoding: 'utf8', timeout: 5000,
    env: { PATH: dir + path.delimiter + process.env.PATH, GITHUB_SHA: sha,
      DOWNLOAD_OUTCOME: outcome, EXPECTED_HASH: expected, DOWNLOADED_HASH: downloaded },
  })
  assert.ifError(result.error)
  assert.equal(result.signal, null)
  const calls = path.join(dir, 'calls')
  return { ...result, dist, calls: fs.existsSync(calls) ? fs.readFileSync(calls, 'utf8').trim().split('\n') : [] }
}

test('同一提交的完整下载直接复用，不安装或重建', t => {
  const result = exercise(t)
  assert.equal(result.status, 0, result.stderr)
  assert.deepEqual(result.calls, [])
  assert.ok(fs.existsSync(path.join(result.dist, 'downloaded.js')))
  assert.doesNotMatch(result.stdout, /::warning/)
})

for (const [reason, options] of Object.entries({
  未上传: { outcome: 'skipped', installed: true },
  下载失败: { outcome: 'failure' },
  摘要为空: { expected: '', downloaded: '' },
  摘要不符: { downloaded: 'd'.repeat(64) },
  缺少入口: { entry: '' },
  提交不符: { entry: outdated },
  缺少挂载点: { entry: html.replace('id="app"', '') },
  缺少标题: { entry: html.replace('<title>', '') },
})) {
  test(reason + '时警告并重建，只安装一次依赖', t => {
    const result = exercise(t, options)
    assert.equal(result.status, 0, result.stderr)
    assert.match(result.stdout + result.stderr, /::warning/)
    assert.deepEqual(result.calls, options.installed ? ['run build'] : ['ci', 'run build'])
    assert.equal(fs.readFileSync(path.join(result.dist, 'index.html'), 'utf8').trim(), html)
    assert.ok(!fs.existsSync(path.join(result.dist, 'downloaded.js')))
  })
}

for (const fail of ['install', 'build', 'empty', 'revision']) {
  test('回退失败必须阻断后续步骤 ' + fail, t => {
    const result = exercise(t, { outcome: 'failure', fail })
    assert.notEqual(result.status, 0)
    assert.deepEqual(result.calls, fail === 'install' ? ['ci'] : ['ci', 'run build'])
  })
}
