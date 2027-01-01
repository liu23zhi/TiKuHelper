const { test } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount } = require('@vue/test-utils')
const { routerKey } = require('vue-router')
const Antd = require('ant-design-vue')
const PageHeader = require('../../src/components/PageHeader/index.vue')
const { siteName } = require('../../src/utils/siteName.js')

function renderHeader(t, revision, hasLogout = false) {
  const previous = process.env.VUE_APP_SOURCE_REVISION
  try {
    if (revision === undefined) delete process.env.VUE_APP_SOURCE_REVISION
    else process.env.VUE_APP_SOURCE_REVISION = revision
    const wrapper = mount(PageHeader, {
      props: { hasLogout },
      global: { plugins: [Antd], provide: { [routerKey]: {} } },
    })
    t.after(() => wrapper.unmount())
    return wrapper
  } finally {
    if (previous === undefined) delete process.env.VUE_APP_SOURCE_REVISION
    else process.env.VUE_APP_SOURCE_REVISION = previous
  }
}

test('login and console headers show eight commit digits and the full native hover title', t => {
  for (const [revision, hasLogout] of [['0123456789abcdef'.repeat(2) + 'deadbeef', false], ['89abcdef01234567'.repeat(4), true]]) {
    const header = renderHeader(t, revision, hasLogout)
    const badge = header.get('.brand .source-version')
    assert.equal(badge.text(), revision.slice(0, 8))
    assert.equal(badge.element.title, revision)
    assert.equal(header.get('.brand-text').text(), siteName.value)
    assert.equal(header.find('.logout-btn').exists(), hasLogout)
  }
})

test('missing, placeholder, abbreviated or malformed revisions leave no version badge', t => {
  for (const revision of [undefined, '', 'development', '1234abcd', 'g'.repeat(40), 'a'.repeat(41)]) {
    const header = renderHeader(t, revision)
    assert.equal(header.find('.source-version').exists(), false, String(revision))
    assert.equal(header.get('.brand-text').text(), siteName.value)
  }
})
