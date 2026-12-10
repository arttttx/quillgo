// @ts-check
'use strict';
// Registers every command. Each module gets the shared context and returns
// its disposables.

/**
 * @typedef {object} Context
 * @property {import('../views').Views} views
 * @property {import('../diagnostics').CliDiagnostics} diagnostics
 * @property {import('../lsp').ModeController} modes
 */

const vscode = require('vscode');
const N = require('../names');

/**
 * @param {Context} ctx
 * @returns {vscode.Disposable[]}
 */
function registerAll(ctx) {
  return [
    ...require('./gen').register(ctx),
    ...require('./backport').register(ctx),
    ...require('./port').register(ctx),
    ...require('./terminal').register(),
    vscode.commands.registerCommand(`${N.SECTION}.restartLanguageServer`, async () => {
      await ctx.modes.ensureStarted();
      await ctx.modes.restart();
    }),
  ];
}

module.exports = { registerAll };
