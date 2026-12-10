// @ts-check
'use strict';
// CLI-mode diagnostics: `<cli> check -stdin <abs file>` in the file's directory
// with the editor buffer on stdin. It type-checks the whole package, so errors
// are attributed to whichever file of the package they name; files that no
// longer have errors are cleared per package directory.

const vscode = require('vscode');
const fs = require('fs');
const path = require('path');
const N = require('./names');
const cli = require('./cli');
const { parseQgoOutput, byteColToChar, tokenRange } = require('./parse');
const { isLintable } = require('./docs');

/** @typedef {(line: number) => string | null} LineSource  0-based line -> text */

/**
 * @param {string} fsPath
 * @param {vscode.TextDocument} doc  the document that was checked (its buffer wins)
 * @returns {LineSource}
 */
function lineSource(fsPath, doc) {
  const open = doc.uri.fsPath === fsPath ? doc
    : vscode.workspace.textDocuments.find(d => d.uri.scheme === 'file' && d.uri.fsPath === fsPath);
  if (open) return i => (i < open.lineCount ? open.lineAt(i).text : null);
  let lines = /** @type {string[]} */ ([]);
  try {
    lines = fs.readFileSync(fsPath, 'utf8').split(/\r?\n/);
  } catch (_) { /* file vanished */ }
  return i => (i < lines.length ? lines[i] : null);
}

/**
 * From the exact column to the end of the token; the whole line if there is no column.
 * @param {LineSource} lineOf
 * @param {number} line  1-based
 * @param {number | null} col
 */
function rangeFor(lineOf, line, col) {
  const l = Math.max(0, line - 1);
  const text = lineOf(l);
  if (text === null) return new vscode.Range(l, 0, l, 0);
  if (!col) return new vscode.Range(l, text.search(/\S|$/), l, text.length);
  const [s, e] = tokenRange(text, byteColToChar(text, col));
  return new vscode.Range(l, s, l, e);
}

/**
 * CLI output -> Map(fsPath -> Diagnostic[]). Lines without a position (for
 * example a crash trace) become ONE diagnostic at the top of `doc`.
 * @param {vscode.TextDocument} doc
 * @param {string} out
 * @param {string} cwd
 * @returns {Map<string, vscode.Diagnostic[]>}
 */
function toDiagnostics(doc, out, cwd) {
  /** @type {Map<string, vscode.Diagnostic[]>} */
  const byFile = new Map();
  /** @type {Map<string, LineSource>} */
  const cache = new Map();
  const linesOf = (/** @type {string} */ f) => {
    let src = cache.get(f);
    if (!src) cache.set(f, src = lineSource(f, doc));
    return src;
  };
  const add = (/** @type {string} */ file, /** @type {vscode.Diagnostic} */ d) => {
    d.source = N.CLI;
    const list = byFile.get(file);
    if (list) list.push(d); else byFile.set(file, [d]);
  };
  /** @type {string[]} */
  const unlocated = [];
  for (const e of parseQgoOutput(out, cwd)) {
    if (!e.file) {
      unlocated.push(e.message);
      continue;
    }
    const diag = new vscode.Diagnostic(rangeFor(linesOf(e.file), e.line, e.col), e.message, vscode.DiagnosticSeverity.Error);
    if (e.related.length) {
      diag.relatedInformation = e.related.map(r => new vscode.DiagnosticRelatedInformation(
        new vscode.Location(vscode.Uri.file(r.file), rangeFor(linesOf(r.file), r.line, r.col)), r.message));
    }
    add(e.file, diag);
  }
  if (unlocated.length) {
    const more = unlocated.length > 1 ? ` (+${unlocated.length - 1} more lines in Output > ${N.DISPLAY})` : '';
    add(doc.uri.fsPath, new vscode.Diagnostic(rangeFor(linesOf(doc.uri.fsPath), 1, null), unlocated[0] + more, vscode.DiagnosticSeverity.Error));
  }
  return byFile;
}

class CliDiagnostics {
  /** @param {() => boolean} active  false while the language server owns diagnostics */
  constructor(active) {
    this.active = active;
    this.collection = vscode.languages.createDiagnosticCollection(N.LANG);
    /** @type {Map<string, NodeJS.Timeout>} uri -> pending timer */
    this.timers = new Map();
    /** @type {Map<string, vscode.CancellationTokenSource>} uri -> running check */
    this.running = new Map();
    /** @type {Map<string, Set<string>>} package dir -> uris that got diagnostics from it */
    this.dirFiles = new Map();
  }

  /** @param {vscode.TextDocument} doc @param {number} delay ms */
  schedule(doc, delay) {
    const key = doc.uri.toString();
    clearTimeout(this.timers.get(key));
    this.timers.set(key, setTimeout(() => {
      this.timers.delete(key);
      this.lint(doc);
    }, delay));
  }

  /** Re-checks every open document of this language. */
  scheduleAll() {
    for (const d of vscode.workspace.textDocuments) if (isLintable(d)) this.schedule(d, 0);
  }

  /** @param {vscode.TextDocument} doc */
  async lint(doc) {
    if (!this.active() || doc.isClosed || !isLintable(doc)) return;
    if (!cli.cfg(doc.uri).get('diagnostics.enable')) return;
    const key = doc.uri.toString();
    this.running.get(key)?.cancel(); // a newer buffer supersedes the running check
    const cts = new vscode.CancellationTokenSource();
    this.running.set(key, cts);
    const file = doc.uri.fsPath;
    const dir = path.dirname(file);
    const res = await cli.qgo(['check', '-stdin', file], file, { cwd: dir, stdin: doc.getText(), token: cts.token, quiet: true });
    if (this.running.get(key) === cts) this.running.delete(key);
    cts.dispose();
    if (res.cancelled || doc.isClosed || !this.active()) return;
    if (res.spawnError || res.setupError) {
      this.collection.delete(doc.uri);
      return;
    }
    if (res.timedOut || res.truncated) {
      cli.log(res.stderr.trim()); // keep the previous diagnostics rather than claiming "no errors"
      return;
    }
    if (res.code !== 0 && res.stderr.trim()) cli.log(res.stderr.trimEnd());
    this.apply(dir, doc, res.code === 0 ? new Map() : toDiagnostics(doc, `${res.stdout}\n${res.stderr}`, dir));
  }

  /**
   * @param {string} dir
   * @param {vscode.TextDocument} doc
   * @param {Map<string, vscode.Diagnostic[]>} byFile
   */
  apply(dir, doc, byFile) {
    const prev = this.dirFiles.get(dir) || new Set();
    const next = new Set([doc.uri.toString()]);
    this.collection.set(doc.uri, byFile.get(doc.uri.fsPath) || []);
    for (const [file, diags] of byFile) {
      const uri = vscode.Uri.file(file);
      next.add(uri.toString());
      this.collection.set(uri, diags);
    }
    for (const u of prev) if (!next.has(u)) this.collection.delete(vscode.Uri.parse(u));
    this.dirFiles.set(dir, next);
  }

  /**
   * A document closed: drop its diagnostics, and the whole package's once no
   * document of that package is open any more (they would go stale).
   * @param {vscode.TextDocument} doc
   */
  onClose(doc) {
    if (doc.uri.scheme !== 'file') return;
    const key = doc.uri.toString();
    clearTimeout(this.timers.get(key));
    this.timers.delete(key);
    this.running.get(key)?.cancel();
    this.collection.delete(doc.uri);
    const dir = path.dirname(doc.uri.fsPath);
    const stillOpen = vscode.workspace.textDocuments.some(d => !d.isClosed && d !== doc && isLintable(d) && path.dirname(d.uri.fsPath) === dir);
    if (!stillOpen) {
      for (const u of this.dirFiles.get(dir) || []) this.collection.delete(vscode.Uri.parse(u));
      this.dirFiles.delete(dir);
    }
  }

  clear() {
    for (const t of this.timers.values()) clearTimeout(t);
    this.timers.clear();
    for (const c of this.running.values()) c.cancel();
    this.running.clear();
    this.collection.clear();
    this.dirFiles.clear();
  }

  dispose() {
    this.clear();
    this.collection.dispose();
  }
}

module.exports = { CliDiagnostics, toDiagnostics, rangeFor };
