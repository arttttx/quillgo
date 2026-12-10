// @ts-check
'use strict';
// Read-only side views (generated Go, backport preview, port preview) served
// by one TextDocumentContentProvider. Each kind registers how to compute its
// content; the URI carries the kind and the source document:
//
//   <lang>-view:/abs/foo.qgo.go?{"kind":"generated","src":"file:///abs/foo.qgo"}

const vscode = require('vscode');
const N = require('./names');

const SCHEME = `${N.LANG}-view`;

/**
 * @typedef {object} ViewKind
 * @property {string} suffix     appended to the source path (also picks the tab title)
 * @property {string} language   language id of the view
 * @property {(doc: vscode.TextDocument) => Promise<string>} compute
 */

/** @implements {vscode.TextDocumentContentProvider} */
class Views {
  constructor() {
    /** @type {vscode.EventEmitter<vscode.Uri>} */
    this.emitter = new vscode.EventEmitter();
    this.onDidChange = this.emitter.event;
    /** @type {Map<string, ViewKind>} */
    this.kinds = new Map();
    /** @type {Map<string, string>} view uri -> content already computed by a command (used once) */
    this.prefilled = new Map();
  }

  /** @param {string} name @param {ViewKind} kind */
  define(name, kind) {
    this.kinds.set(name, kind);
  }

  /** @param {vscode.Uri} uri */
  static parse(uri) {
    try {
      const q = JSON.parse(decodeURIComponent(uri.query));
      return { kind: String(q.kind), src: vscode.Uri.parse(String(q.src)) };
    } catch (_) {
      return undefined;
    }
  }

  /** @param {vscode.Uri} uri */
  async provideTextDocumentContent(uri) {
    const key = uri.toString();
    const pre = this.prefilled.get(key);
    if (pre !== undefined) {
      this.prefilled.delete(key);
      return pre;
    }
    const q = Views.parse(uri);
    const kind = q && this.kinds.get(q.kind);
    if (!q || !kind) return '// unknown view\n';
    const doc = vscode.workspace.textDocuments.find(d => d.uri.toString() === q.src.toString()) ||
      await vscode.workspace.openTextDocument(q.src).then(d => d, () => undefined);
    if (!doc) return `// ${q.src.fsPath} no longer exists\n`;
    return kind.compute(doc);
  }

  /**
   * Opens (or refreshes) the view of `doc` beside the editor.
   * @param {vscode.TextDocument} doc
   * @param {string} name   kind name
   * @param {string} [content]  already computed content (skips one compute)
   */
  async open(doc, name, content) {
    const kind = this.kinds.get(name);
    if (!kind) throw new Error(`unknown view kind ${name}`);
    const uri = vscode.Uri.from({
      scheme: SCHEME,
      path: doc.uri.path + kind.suffix,
      query: encodeURIComponent(JSON.stringify({ kind: name, src: doc.uri.toString() })),
    });
    if (content !== undefined) this.prefilled.set(uri.toString(), content);
    this.emitter.fire(uri); // refresh if already open
    let view = await vscode.workspace.openTextDocument(uri);
    if (view.languageId !== kind.language) {
      view = await vscode.languages.setTextDocumentLanguage(view, kind.language).then(v => v, () => view);
    }
    await vscode.window.showTextDocument(view, { viewColumn: vscode.ViewColumn.Beside, preserveFocus: true, preview: true });
  }

  /** Refreshes every open view of `doc` (after a save). @param {vscode.TextDocument} doc */
  refreshFor(doc) {
    const src = doc.uri.toString();
    for (const d of vscode.workspace.textDocuments) {
      if (d.uri.scheme === SCHEME && Views.parse(d.uri)?.src.toString() === src) this.emitter.fire(d.uri);
    }
  }

  dispose() {
    this.emitter.dispose();
    this.prefilled.clear();
  }
}

/**
 * Text shown in a view when the CLI failed.
 * @param {string} what  e.g. "qgo backport"
 * @param {string} file
 * @param {string} stderr
 */
function failureText(what, file, stderr) {
  const msg = (stderr || '').trim() || '(no output)';
  return `// ${what} failed for ${file}\n//\n${msg.split('\n').map(l => `// ${l}`).join('\n')}\n`;
}

module.exports = { Views, SCHEME, failureText };
