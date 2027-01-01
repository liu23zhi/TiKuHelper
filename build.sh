#!/usr/bin/env bash
set -euo pipefail

IMAGE_NAME="${IMAGE_NAME:-tiku-adapter}"
IMAGE_TAG="${1:-latest}"
FULL_IMAGE_NAME="${IMAGE_NAME}:${IMAGE_TAG}"

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

echo "Building Docker image: ${FULL_IMAGE_NAME}"
revision="${VUE_APP_SOURCE_REVISION:-}"
if [[ -e "${SCRIPT_DIR}/.git" ]]; then
  revision="$(git -C "${SCRIPT_DIR}" rev-parse --verify 'HEAD^{commit}' 2>/dev/null || printf '%s' "$revision")"
fi
docker build --build-arg "VUE_APP_SOURCE_REVISION=$revision" -t "${FULL_IMAGE_NAME}" -f "${SCRIPT_DIR}/Dockerfile" "${SCRIPT_DIR}"

echo "Done: ${FULL_IMAGE_NAME}"
