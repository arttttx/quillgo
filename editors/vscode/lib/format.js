// @ts-check
'use strict';
// CLI-mode document formatter: `<cli> fmt -stdin`. Registered only while the
// language server is not active (the server formats in LSP mode), so there is
// never more than one formatter for the language.

const vscode = require('vscode');
const path = require('path');
const N = require('./names');
const cli = require('./cli');

/** @implements {vscode.DocumentFormattingEditProvider} */
class CliFormatter {
  /**
   * @param {vscode.TextDocument} doc
   * @param {vscode.FormattingOptions} _options
   * @param {vscode.CancellationToken} token
   */
  async provideDocumentFormattingEdits(doc, _options, token) {
    const file = doc.uri.fsPath;
    const src = doc.getText();
    const res = await cli.qgo(['fmt', '-stdin'], file, { cwd: path.dirname(file), stdin: src, token, timeout: 30_000 });
    if (res.code !== 0) {
      if (!cli.failedToRun(res)) cli.log(`${N.CLI} fmt: ${cli.firstLine(res)}`);
      return [];
    }
    // the buffer changed while formatting: the edit would clobber it
    if (token.isCancellationRequested || doc.getText() !== src || !res.stdout || res.stdout === src) return [];
    const all = new vscode.Range(doc.positionAt(0), doc.positionAt(src.length));
    return [vscode.TextEdit.replace(all, res.stdout)];
  }
}

class FormatterRegistration {
  constructor() {
    /** @type {vscode.Disposable | undefined} */
    this.registration = undefined;
  }

  register() {
    if (!this.registration) {
      this.registration = vscode.languages.registerDocumentFormattingEditProvider({ scheme: 'file', language: N.LANG }, new CliFormatter());
    }
  }

  unregister() {
    this.registration?.dispose();
    this.registration = undefined;
  }

  dispose() {
    this.unregister();
  }
}

module.exports = { CliFormatter, FormatterRegistration };
