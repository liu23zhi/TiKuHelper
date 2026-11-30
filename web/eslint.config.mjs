import babelParser from '@babel/eslint-parser'
import js from '@eslint/js'
import { defineConfig } from 'eslint/config'
import vue from 'eslint-plugin-vue'
import globals from 'globals'

export default defineConfig(
  {
    files: ['**/*.{js,jsx,vue,mjs,cjs}'],
    extends: [vue.configs['flat/essential'], js.configs.recommended],
    languageOptions: {
      globals: { ...globals.browser, ...globals.node },
    },
    rules: {
      // The legacy Vue base preset enabled both on the whole lint cohort.
      'vue/comment-directive': 'error',
      'vue/jsx-uses-vars': 'error',
      // Preserve ESLint 8 recommendations that were removed from the preset.
      // ESLint 10's no-new-native-nonconstructor supersedes no-new-symbol.
      'no-extra-semi': 'error',
      'no-inner-declarations': ['error', 'functions', { blockScopedFunctions: 'disallow' }],
      'no-mixed-spaces-and-tabs': 'error',
    },
  },
  {
    files: ['**/*.jsx'],
    languageOptions: { parserOptions: { ecmaFeatures: { jsx: true } } },
  },
  {
    files: ['**/*.cjs'],
    languageOptions: { sourceType: 'commonjs' },
  },
  {
    files: ['**/*.vue'],
    languageOptions: {
      // Keep vue-eslint-parser on the SFC and use Babel for its script blocks.
      parserOptions: {
        parser: babelParser,
        requireConfigFile: false,
        babelOptions: { babelrc: false, configFile: false },
      },
    },
  },
)
