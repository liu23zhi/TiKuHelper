import test from 'node:test'
import assert from 'node:assert/strict'
import {
  describeScriptAdminAction,
  describeScriptUploadGate,
  validateScriptUploadFile,
} from './scriptUploadGate.mjs'

test('版本标签可留空，斜杠、长标签和数字短标签都不会阻止上传', () => {
  for (const version of ['', '   ', '6.0', 'release / notes', '长'.repeat(90)]) {
    assert.deepEqual(describeScriptUploadGate({ version, nativeLeaseConfirmed: false }), { disabled: false, message: '' })
  }
})

test('上传中不可重复提交，且文案说明正在上传', () => {
  const gate = describeScriptUploadGate({ version: '1.0.0', uploading: true })
  assert.equal(gate.disabled, true)
  assert.match(gate.message, /正在上传/)
})

test('选中的文件不是 .exe 时拦下并说明原因', () => {
  assert.match(validateScriptUploadFile({ name: 'a.zip' }), /\.exe/)
  assert.equal(validateScriptUploadFile({ name: 'A.EXE' }), '')
  const gate = describeScriptUploadGate({ version: '1.0.0', file: { name: 'a.zip' } })
  assert.equal(gate.disabled, true)
  assert.match(gate.message, /\.exe/)
})

test('诉求③：管理员动作语义是「上传 EXE 新版本」，不是「新建脚本」', () => {
  const action = describeScriptAdminAction()
  assert.equal(action.primaryLabel, '上传 EXE')
  assert.equal(action.target, 'script-versions/upload')
  // 提示必须明确「上传不会创建脚本」，否则管理员会以为上传完就多了一条记录。
  assert.match(action.hint, /不会创建脚本/)
})
