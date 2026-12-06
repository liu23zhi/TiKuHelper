const EXE_SUFFIX = '.exe'

/** 文件名必须是 .exe（不区分大小写）。 */
export function validateScriptUploadFile(file) {
  const name = String(file?.name ?? '')
  if (!name) return '请选择要上传的 EXE 文件'
  if (!name.toLowerCase().endsWith(EXE_SUFFIX)) return '只允许上传 .exe 文件'
  return ''
}

/**
 * 上传按钮的可提交判据。返回 { disabled, message }。
 *
 * message 是**缺什么**的具体说明（不是「请填写完整」这种无用文案）：
 * 按钮 disabled 时界面上必须能读到它，用户才知道该补什么。
 */
export function describeScriptUploadGate({ uploading = false, file = null } = {}) {
  if (uploading) return { disabled: true, message: '正在上传，请稍候' }
  if (file) {
    const fileError = validateScriptUploadFile(file)
    if (fileError) return { disabled: true, message: fileError }
  }
  return { disabled: false, message: '' }
}

/**
 * 管理员动作的文案与目标（诉求 ③：「管理员上传 exe，不是新建脚本」）。
 *
 * 管理视图的主操作是「上传 EXE 新版本」，`script-versions/upload`；
 * 「新建脚本」属于用户侧动作，管理视图不给这个入口。
 */
export function describeScriptAdminAction() {
  return {
    primaryLabel: '上传 EXE',
    // 明确写「不创建脚本」，避免管理员以为上传完就多了一条脚本记录。
    hint: '上传后自动发布为最新版本，已有脚本会原子切换到新版本；上传不会创建脚本记录。',
    target: 'script-versions/upload',
  }
}
