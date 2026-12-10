// @ts-check
'use strict';
// Which documents belong to this language, language-id switching for tagged
// .go files, and small editor helpers shared by the commands.

const vscode = require('vscode');
const N = require('./names');
const { hasQgoBuildTag, isGeneratedGo } = require('./parse');

/** @typedef {vscode.TextDocument} Doc */

/** A source file of this language (gen/backport only handle these). @param {Doc | undefined} doc */
function isQgoFile(doc) {
  return !!doc && doc.uri.scheme === 'file' && doc.uri.fsPath.endsWith(N.EXT);
}

/** A .go file carrying the build tag, whatever its current language id. @param {Doc | undefined} doc */
function isTaggedGo(doc) {
  return !!doc && doc.uri.scheme === 'file' && doc.uri.fsPath.endsWith('.go') &&
    (doc.languageId === 'go' || doc.languageId === N.LANG) && hasQgoBuildTag(doc.getText());
}

/** Linted / served by the language server. @param {Doc | undefined} doc */
function isLintable(doc) {
  return isQgoFile(doc) || isTaggedGo(doc);
}

/**
 * Plain .go that `port` can take: language go, not tagged, not generated.
 * @param {Doc | undefined} doc
 */
function isPortableGo(doc) {
  if (!doc || doc.uri.scheme !== 'file' || doc.languageId !== 'go' || !doc.uri.fsPath.endsWith('.go')) return false;
  const text = doc.getText();
  return !hasQgoBuildTag(text) && !isGeneratedGo(text);
}

/**
 * Tagged .go -> language id of this language; a .go file that lost its tag ->
 * back to go. Returns the (possibly new) document.
 * @param {Doc} doc
 * @returns {Promise<Doc>}
 */
async function syncLanguage(doc) {
  if (!doc || doc.uri.scheme !== 'file' || !doc.uri.fsPath.endsWith('.go') || doc.isClosed) return doc;
  const tagged = hasQgoBuildTag(doc.getText());
  if ((doc.languageId === 'go' && tagged) || (doc.languageId === N.LANG && !tagged)) {
    try {
      return await vscode.languages.setTextDocumentLanguage(doc, tagged ? N.LANG : 'go');
    } catch (_) { /* document closed meanwhile */ }
  }
  return doc;
}

/**
 * The active editor's document if it satisfies pred, else shows an error.
 * @param {(d: Doc | undefined) => boolean} pred
 * @param {string} what  e.g. "a .qgo file"
 */
function activeDoc(pred, what) {
  const doc = vscode.window.activeTextEditor?.document;
  if (!pred(doc)) {
    vscode.window.showErrorMessage(`${N.DISPLAY}: open ${what} first.`);
    return undefined;
  }
  return doc;
}

/**
 * Document for a command argument (explorer / editor title URI) or the active
 * editor, checked with pred.
 * @param {unknown} arg
 * @param {(d: Doc | undefined) => boolean} pred
 * @param {string} what
 * @returns {Promise<Doc | undefined>}
 */
async function docFromArg(arg, pred, what) {
  if (arg instanceof vscode.Uri && arg.scheme === 'file') {
    const doc = vscode.workspace.textDocuments.find(d => d.uri.toString() === arg.toString()) ||
      await vscode.workspace.openTextDocument(arg).then(d => d, () => undefined);
    if (pred(doc)) return doc;
    vscode.window.showErrorMessage(`${N.DISPLAY}: ${arg.fsPath} is not ${what}.`);
    return undefined;
  }
  return activeDoc(pred, what);
}

/**
 * Saves the document if dirty; false (with a message) if the save failed or
 * was cancelled, in which case the caller must not run the CLI on stale disk
 * contents.
 * @param {Doc} doc
 */
async function saveIfDirty(doc) {
  if (!doc.isDirty) return true;
  if (await doc.save()) return true;
  vscode.window.showErrorMessage(`${N.DISPLAY}: could not save ${doc.uri.fsPath}; nothing was run.`);
  return false;
}

/**
 * Closes every tab showing uri (after the file was deleted by the CLI).
 * @param {vscode.Uri} uri
 */
async function closeEditorsFor(uri) {
  const groups = vscode.window.tabGroups;
  if (!groups) return;
  const key = uri.toString();
  /** @type {vscode.Tab[]} */
  const tabs = [];
  for (const g of groups.all) {
    for (const t of g.tabs) {
      const input = /** @type {{uri?: vscode.Uri, modified?: vscode.Uri}} */ (t.input || {});
      const u = input.uri || input.modified;
      if (u && u.toString() === key) tabs.push(t);
    }
  }
  if (tabs.length) await groups.close(tabs);
}

/** Opens a file in the side column. @param {string} file */
function showBeside(file) {
  return vscode.window.showTextDocument(vscode.Uri.file(file), { viewColumn: vscode.ViewColumn.Beside });
}

/** "1 file" / "2 files". @param {number} n @param {string} word */
function plural(n, word) {
  return `${n} ${word}${n === 1 ? '' : 's'}`;
}

module.exports = {
  isQgoFile, isTaggedGo, isLintable, isPortableGo, syncLanguage, activeDoc, docFromArg, saveIfDirty,
  closeEditorsFor, showBeside, plural,
};
