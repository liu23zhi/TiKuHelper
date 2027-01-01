const { execFileSync } = require('node:child_process')
const { existsSync } = require('node:fs')
const path = require('node:path')

const fullCommit = /^[0-9a-f]{40}(?:[0-9a-f]{24})?$/i

// Docker 的构建上下文没有 .git。CI 与镜像构建显式提供检出的提交号。
function sourceRevision(root = path.resolve(__dirname, '../..'), supplied = process.env.VUE_APP_SOURCE_REVISION) {
  const value = (supplied || '').trim()
  if (fullCommit.test(value)) return value
  // 工作树中的 .git 可以是文件。源码包不能误用外层仓库的 HEAD。
  if (!existsSync(path.join(root, '.git'))) return ''
  try {
    const revision = execFileSync('git', ['rev-parse', '--verify', 'HEAD^{commit}'], {
      cwd: root, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'],
    }).trim()
    return fullCommit.test(revision) ? revision : ''
  } catch {
    return ''
  }
}

module.exports = sourceRevision
if (require.main === module) process.stdout.write(sourceRevision())
