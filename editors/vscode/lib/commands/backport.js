// @ts-check
'use strict';
// "Backport to Go": preview (read-only view) and write (foo.go next to foo.qgo).
// backport needs the package's types from disk, so both save first.

const vscode = require('vscode');
const fs = require('fs');
const path = require('path');
const N = require('../names');
const cli = require('../cli');
const { activeDoc, isQgoFile, saveIfDirty, showBeside } = require('../docs');
const { failureText } = require('../views');

/** @typedef {import('./index').Context} Context */

const activeQgo = () => activeDoc(isQgoFile, `a ${N.EXT} file`);

/** @param {vscode.Uri} uri */
function styleArgs(uri) {
  const s = cli.cfg(uri).get('backport.style');
  return typeof s === 'string' && s ? ['-style', s] : [];
}

/** @param {vscode.TextDocument} doc */
async function backportText(doc) {
  const file = doc.uri.fsPath;
  const res = await cli.qgo(['backport', ...styleArgs(doc.uri), file], file, { cwd: path.dirname(file) });
  return res.code === 0 && res.stdout ? res.stdout : failureText(`${N.CLI} backport`, file, res.stderr);
}

/** @param {Context} ctx */
function register(ctx) {
  ctx.views.define('backport', { suffix: '.backport.go', language: 'go', compute: backportText });

  async function preview() {
    const doc = activeQgo();
    if (!doc || !await saveIfDirty(doc)) return;
    await ctx.views.open(doc, 'backport');
  }

  async function write() {
    const doc = activeQgo();
    if (!doc || !await saveIfDirty(doc)) return;
    const file = doc.uri.fsPath;
    const dst = file.slice(0, -N.EXT.length) + '.go';
    const dstBase = path.basename(dst);
    const run = (/** @type {boolean} */ force) => cli.qgoWithProgress(`backport ${path.basename(file)}`,
      ['backport', '-w', ...(force ? ['-f'] : []), ...styleArgs(doc.uri), file], file, { cwd: path.dirname(file) });
    const askOverwrite = async () =>
      (await vscode.window.showWarningMessage(`${N.DISPLAY}: ${dstBase} already exists.`, { modal: true }, 'Overwrite')) === 'Overwrite';

    let force = false;
    if (fs.existsSync(dst)) {
      if (!await askOverwrite()) return;
      force = true;
    }
    let res = await run(force);
    if (!force && res.code !== 0 && /already exists/.test(res.stderr)) {
      if (!await askOverwrite()) return;
      res = await run(true);
    }
    if (cli.failedToRun(res)) return;
    if (res.code !== 0) {
      if (res.stdout.trim()) cli.log(res.stdout.trimEnd());
      vscode.window.showErrorMessage(`${N.DISPLAY}: ${N.CLI} backport failed: ${cli.firstLine(res)}`, 'Show Output').then(p => p && cli.showOutput());
      return;
    }
    const pick = await vscode.window.showInformationMessage(`${N.DISPLAY}: wrote ${dstBase}`, 'Open');
    if (pick) await showBeside(dst);
  }

  return [
    vscode.commands.registerCommand(`${N.SECTION}.backportPreview`, preview),
    vscode.commands.registerCommand(`${N.SECTION}.backportWrite`, write),
  ];
}

module.exports = { register, backportText, styleArgs };
