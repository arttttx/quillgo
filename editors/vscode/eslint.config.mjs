// ESLint flat config (eslint 9). Run: npm run lint
import js from '@eslint/js';
import globals from 'globals';

export default [
  { ignores: ['dist/**', 'node_modules/**', '*.vsix'] },
  js.configs.recommended,
  {
    files: ['**/*.js'],
    languageOptions: {
      ecmaVersion: 2022,
      sourceType: 'commonjs',
      globals: { ...globals.node },
    },
    rules: {
      'no-unused-vars': ['error', { argsIgnorePattern: '^_', caughtErrorsIgnorePattern: '^_' }],
      'prefer-const': 'error',
      'no-var': 'error',
      eqeqeq: ['error', 'always'],
      'no-shadow': 'error',
      'no-return-await': 'error',
      'no-promise-executor-return': 'error',
      'no-unused-expressions': ['error', { allowShortCircuit: true }],
      curly: ['error', 'multi-line'],
    },
  },
];
