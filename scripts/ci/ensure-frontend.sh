#!/usr/bin/env bash
# 在检出目录运行。仅复用本次构建的完整产物，不能把下载残留嵌入 Go。
set -euo pipefail
cd web
: "${GITHUB_SHA:?需要本次检出的提交号}"

valid_index() {
  [[ -s dist/index.html ]] &&
    grep -Fq "name=\"source-revision\" content=\"$GITHUB_SHA\"" dist/index.html &&
    grep -Fq 'id="app"' dist/index.html &&
    grep -Fq '<title>' dist/index.html
}

if [[ "${DOWNLOAD_OUTCOME:-}" == success && -n "${EXPECTED_HASH:-}" &&
      "$EXPECTED_HASH" == "${DOWNLOADED_HASH:-}" ]] && valid_index; then
  echo '前端产物与本次构建一致，直接复用。'
  exit 0
fi

echo '::warning::本次前端产物缺失、下载失败或校验不符，将从当前提交重新构建。'
rm -rf -- dist
# PR 后端集成作业已提前用同一份锁文件安装依赖。
if [[ ! -d node_modules ]]; then
  npm ci
fi
VUE_APP_SOURCE_REVISION="$GITHUB_SHA" npm run build
if ! valid_index; then
  echo '::error::重新构建的前端入口缺失、内容不完整或提交号不符。'
  exit 1
fi
