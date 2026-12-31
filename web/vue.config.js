const path = require('node:path')
const { defineConfig } = require('@vue/cli-service')
const sourceRevision = require('./scripts/source-revision.cjs')

process.env.VUE_APP_SOURCE_REVISION = sourceRevision()

const cliServiceDir = path.dirname(require.resolve('@vue/cli-service/package.json')) + path.sep
// These packages contain polyfills or webpack internals that must be left as-is.
const untranspiled = /[\\/]node_modules[\\/](?:core-js|webpack|webpack-4|css-loader|mini-css-extract-plugin|promise-polyfill|html-webpack-plugin|whatwg-fetch)[\\/]/

module.exports = defineConfig({
  // Bound production minifier workers on high-core hosts and in CI.
  parallel: 2,
  chainWebpack(config) {
    const js = config.module.rule('js').test(/\.m?jsx?$/)
    js.exclude.add(file => !file || file.startsWith(cliServiceDir) || untranspiled.test(file))
    js.use('babel-loader')
      .loader(require.resolve('babel-loader'))
      .options({ cacheDirectory: true, cacheCompression: false })

    // Route chunks are fetched on demand, not prefetched into the initial navigation.
    config.plugins.delete('prefetch')
  },
  devServer: {
    proxy: {
      "/api": {
        target: 'http://127.0.0.1:8060',
        changeOrigin: true,
      },
      "/adapter-service": {
        target: 'http://127.0.0.1:8060',
        changeOrigin: true,
      },
      "/sqp/api": {
        target: 'http://127.0.0.1:8060',
        changeOrigin: true,
      },
    },
  },
})
