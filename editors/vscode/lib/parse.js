// @ts-check
'use strict';
// Parses `qgo check` output into diagnostics. No vscode dependency, so it can
// be unit-tested with plain node.
//
// `qgo check -stdin <file>` type-checks the whole package and prints every
// error, one per line, Go style, with paths relative to its cwd (absolute
// when outside it):
//
//   ./main.qgo:5:18: undefined: undefinedFn
//   ./main.go:11:6: Config redeclared in this block
//   ./main.qgo:11: 	other declaration of Config      <- tab-indented: related info
//   qgo: some error without a position
//
// Columns are 1-based UTF-8 byte offsets.

const path = require('path');
const { TAG } = require('./names');

// path (may contain spaces, not ':' except a Windows drive letter) : line [: col] : message
const LOC_RE = /^((?:[A-Za-z]:)?[^:\n]+?\.q?go):(\d+)(?::(\d+))?:(.*)$/;
const MORE_RE = /\s*\(and (\d+) more errors?\)\s*$/;

/**
 * @typedef {object} Located
 * @property {string} file      absolute path
 * @property {number} line      1-based
 * @property {number | null} col  1-based UTF-8 byte column, null if unknown
 * @property {string} message
 */
/**
 * @typedef {object} ParsedError
 * @property {string | null} file   null: no location
 * @property {number} line          0 when there is no location
 * @property {number | null} col
 * @property {string} message
 * @property {Located[]} related    continuation lines ("other declaration of X")
 */

/**
 * @param {string} output  combined stdout/stderr of the CLI
 * @param {string} cwd     directory it ran in (relative paths are resolved against it)
 * @returns {ParsedError[]}
 */
function parseQgoOutput(output, cwd) {
  /** @type {ParsedError[]} */
  const results = [];
  for (const rawLine of String(output || '').split(/\r?\n/)) {
    let raw = rawLine.replace(/\s+$/, '');
    if (!raw.trim() || /^exit status \d+$/.test(raw.trim())) continue;
    const mm = MORE_RE.exec(raw);
    if (mm) raw = raw.slice(0, mm.index);
    const m = LOC_RE.exec(raw.trim());
    if (!m) {
      results.push({ file: null, line: 0, col: null, message: raw.trim(), related: [] });
      continue;
    }
    const file = path.resolve(cwd || '.', m[1].trim());
    const line = Number(m[2]);
    const col = m[3] === undefined ? null : Number(m[3]);
    const message = m[4].replace(/^ /, '');
    const prev = results[results.length - 1];
    if (/^\s/.test(message) && prev && prev.file) {
      // Continuation such as "\tother declaration of X". The CLI sorts by
      // position, so it need not follow its error directly: attach it to the
      // latest error mentioning the same final identifier, else the previous one.
      const text = message.trim();
      const word = (/([\p{L}\p{N}_.]+)\W*$/u.exec(text) || [])[1];
      const re = word ? new RegExp(`(^|[^\\p{L}\\p{N}_.])${word.replace(/\./g, '\\.')}($|[^\\p{L}\\p{N}_.])`, 'u') : null;
      const owner = re && [...results].reverse().find(r => r.file && re.test(r.message) && !r.related.some(x => x.message === text));
      (owner || prev).related.push({ file, line, col, message: text });
      continue;
    }
    results.push({ file, line, col, message: message.trim(), related: [] });
  }
  return results;
}

/**
 * go/token columns are 1-based byte offsets (UTF-8); VS Code wants 0-based
 * UTF-16 offsets. Converts using the text of the line.
 * @param {string} lineText
 * @param {number | null} col
 */
function byteColToChar(lineText, col) {
  if (!col || col < 1) return 0;
  const buf = Buffer.from(lineText, 'utf8');
  return buf.subarray(0, Math.min(col - 1, buf.length)).toString('utf8').length;
}

/**
 * Range [start, end) of the token starting at character `ch` of the line:
 * an identifier/number, a string/rune literal, or else a single character.
 * @param {string} lineText
 * @param {number} ch
 * @returns {[number, number]}
 */
function tokenRange(lineText, ch) {
  const rest = lineText.slice(ch);
  const m = /^[\p{L}\p{N}_]+/u.exec(rest) ||
    /^"(?:[^"\\]|\\.)*"?/.exec(rest) ||
    /^`[^`]*`?/.exec(rest) ||
    /^'(?:[^'\\]|\\.)*'?/.exec(rest);
  const len = m ? m[0].length : Math.min(1, rest.length);
  if (len === 0) {
    // past the end of the line: flag the last character, if any
    return lineText.length ? [lineText.length - 1, lineText.length] : [0, 0];
  }
  return [ch, ch + len];
}

const PACKAGE_RE = /^\s*package\s/m;
const TAG_RE = new RegExp(`^//go:build\\s.*(?<![\\w.!])${TAG}(?![\\w.])`, 'm');
const GENERATED_RE = /^\/\/ Code generated .* DO NOT EDIT\.$/m;

/**
 * The part of a Go file before its package clause (build constraints and the
 * "Code generated" marker live there).
 * @param {string} text
 */
function goHeader(text) {
  const m = PACKAGE_RE.exec(text);
  return m ? text.slice(0, m.index) : text;
}

/**
 * True if Go source carries a `//go:build` constraint mentioning the tag (not
 * negated). Same rule as the language server.
 * @param {string} text
 */
function hasQgoBuildTag(text) {
  return TAG_RE.test(goHeader(String(text)));
}

/** True for generated Go ("// Code generated ... DO NOT EDIT."). @param {string} text */
function isGeneratedGo(text) {
  return GENERATED_RE.test(goHeader(String(text)));
}

module.exports = { parseQgoOutput, byteColToChar, tokenRange, hasQgoBuildTag, isGeneratedGo, goHeader };
