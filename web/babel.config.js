module.exports = {
  sourceType: 'unambiguous',
  // Use the project Browserslist; intersect with module support for Vue CLI's modern build.
  targets: process.env.VUE_CLI_MODERN_BUILD ? { esmodules: true } : {},
  presets: [
    ['@babel/preset-env', { modules: false }],
  ],
  plugins: [
    ['babel-plugin-polyfill-corejs3', {
      method: 'usage-global',
      version: require('core-js/package.json').version,
    }],
  ],
  overrides: [{
    // Transpile helper syntax if needed without injecting additional helpers into the runtime.
    exclude: /[\\/]node_modules[\\/]@babel[\\/]runtime[\\/]/,
    plugins: [['@babel/plugin-transform-runtime', {
      version: require('@babel/runtime/package.json').version,
    }]],
  }],
}
