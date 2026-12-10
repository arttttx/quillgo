// @ts-check
'use strict';
// "Run package" / "Test package" in a terminal.
//
// The CLI is the terminal's process itself (shellPath + shellArgs), so no
// shell quoting is involved: paths with spaces, quotes, `$` or non-ASCII work
// the same in bash, zsh, fish, cmd.exe and PowerShell (where a quoted program
// path would otherwise need the `&` call operator).

const vscode = require('vscode');
const fs = require('fs');
const path = require('path');
const N = require('../names');
const cli = require('../cli');
const { activeDoc, isLintable, saveIfDirty } = require('../docs');

/**
 * Directory to run in for a command argument (explorer folder/file) or the active editor.
 * @param {unknown} arg
 * @returns {Promise<{dir: string, file: string} | undefined>}
 */
async function targetDir(arg) {
  if (arg instanceof vscode.Uri && arg.scheme === 'file') {
    const p = arg.fsPath;
    const isDir = fs.existsSync(p) && fs.statSync(p).isDirectory();
    return { dir: isDir ? p : path.dirname(p), file: p };
  }
  const doc = activeDoc(isLintable, `a ${N.EXT} file (or a .go file with //go:build ${N.TAG})`);
  if (!doc || !await saveIfDirty(doc)) return undefined;
  return { dir: path.dirname(doc.uri.fsPath), file: doc.uri.fsPath };
}

/**
 * Terminal options that run `<cli> <sub> .` in dir.
 * @param {string} bin
 * @param {string} sub
 * @param {string} dir
 * @returns {vscode.TerminalOptions}
 */
function terminalOptions(bin, sub, dir) {
  return { name: `${N.CLI} ${sub} ${path.basename(dir)}`, cwd: dir, shellPath: bin, shellArgs: [sub, '.'] };
}

function register() {
  /** @param {string} sub @param {unknown} arg */
  async function runIn(sub, arg) {
    const t = await targetDir(arg);
    if (!t) return;
    let bin;
    try {
      bin = await cli.binary(t.file);
    } catch (e) {
      vscode.window.showErrorMessage(`${N.DISPLAY}: ${cli.errMessage(e)}`);
      return;
    }
    vscode.window.createTerminal(terminalOptions(bin, sub, t.dir)).show();
  }
  return [
    vscode.commands.registerCommand(`${N.SECTION}.run`, arg => runIn('run', arg)),
    vscode.commands.registerCommand(`${N.SECTION}.test`, arg => runIn('test', arg)),
  ];
}

module.exports = { register, terminalOptions };
