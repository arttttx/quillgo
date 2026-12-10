// @ts-check
'use strict';
// "Generate Go" (writes the generated file) and "Show generated Go" (read-only view).

const vscode = require('vscode');
const fsp = require('fs/promises');
const os = require('os');
const path = require('path');
const N = require('../names');
const cli = require('../cli');
const { activeDoc, isQgoFile, saveIfDirty, showBeside } = require('../docs');
const { failureText } = require('../views');

/** @typedef {import('./index').Context} Context */

const activeQgo = () => activeDoc(isQgoFile, `a ${N.EXT} file`);

/**
 * Compile-mode Go for the view: on the real file in its directory when saved
 * (module context matters), on a temp copy of the buffer when dirty. The temp
 * directory is always removed.
 * @param {vscode.TextDocument} doc
 */
async function generatedText(doc) {
  const file = doc.uri.fsPath;
  const args = ['gen', '-pretty', '-stdout'];
  /** @type {import('../cli').RunResult} */
  let res;
  if (!doc.isDirty) {
    res = await cli.qgo([...args, file], file, { cwd: path.dirname(file) });
  } else {
    const dir = await fsp.mkdtemp(path.join(os.tmpdir(), `${N.LANG}-vscode-`));
    try {
      const tmp = path.join(dir, path.basename(file));
      await fsp.writeFile(tmp, doc.getText());
      res = await cli.qgo([...args, tmp], file, { cwd: dir });
      res.stderr = res.stderr.split(tmp).join(file);
    } finally {
      await fsp.rm(dir, { recursive: true, force: true });
    }
  }
  return res.code === 0 && res.stdout ? res.stdout : failureText(`${N.CLI} gen -pretty -stdout`, file, res.stderr);
}

/** @param {Context} ctx */
function register(ctx) {
  ctx.views.define('generated', { suffix: '.go', language: 'go', compute: generatedText });

  async function generate() {
    const doc = activeQgo();
    if (!doc || !await saveIfDirty(doc)) return;
    const file = doc.uri.fsPath;
    const res = await cli.qgo(['gen', file], file, { cwd: path.dirname(file) });
    if (cli.failedToRun(res)) return;
    if (res.code !== 0) {
      vscode.window.showErrorMessage(`${N.DISPLAY}: ${N.CLI} gen failed. ${cli.firstLine(res)}`);
      ctx.diagnostics.schedule(doc, 0);
      return;
    }
    const written = res.stdout.trim().split('\n').filter(Boolean).pop();
    const out = written ? path.resolve(path.dirname(file), written) : undefined;
    const pick = await vscode.window.showInformationMessage(`${N.DISPLAY}: wrote ${written || 'generated Go'}`, ...(out ? ['Open'] : []));
    if (pick && out) await showBeside(out);
  }

  async function showGenerated() {
    const doc = activeQgo();
    if (doc) await ctx.views.open(doc, 'generated');
  }

  return [
    vscode.commands.registerCommand(`${N.SECTION}.generate`, generate),
    vscode.commands.registerCommand(`${N.SECTION}.showGenerated`, showGenerated),
  ];
}

module.exports = { register, generatedText };
