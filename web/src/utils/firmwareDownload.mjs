export function downloadFirmwareImage(image, fileName = 'HidKeyboard.bin', environment = globalThis) {
  if (!(image instanceof Uint8Array)) throw new TypeError('固件镜像格式无效')
  const { Blob, URL, document, setTimeout: schedule } = environment
  if (!document || typeof Blob !== 'function' || !URL || typeof URL.createObjectURL !== 'function') {
    throw new Error('当前浏览器不支持文件下载')
  }

  const blob = new Blob([image], { type: 'application/octet-stream' })
  const objectUrl = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = objectUrl
  link.download = fileName
  link.style.display = 'none'
  document.body.appendChild(link)

  try {
    link.click()
  } finally {
    link.remove()
    const revoke = () => {
      if (typeof URL.revokeObjectURL === 'function') URL.revokeObjectURL(objectUrl)
    }
    if (typeof schedule === 'function') schedule(revoke, 0)
    else revoke()
  }
}
