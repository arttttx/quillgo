'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const path = require('path');
const { tokenize } = require('./tokenize');
const N = require('../lib/names');

const L = N.LANG;
const TRY = `keyword.operator.try.${L}`;
const FALLIBLE = `storage.modifier.fallible.${L}`;

/** scopes of the tokens with exactly `text` on `line` */
function scopesAt(toks, line, text) {
  const found = toks.filter(t => t.line === line && t.text === text);
  assert.ok(found.length, `no token ${JSON.stringify(text)} on line ${line}`);
  return found.map(t => t.scopes.flatMap(s => s.split(' ')));
}
function expectScope(toks, line, text, scope, want = true) {
  for (const s of scopesAt(toks, line, text)) {
    assert.strictEqual(s.includes(scope), want, `line ${line} ${JSON.stringify(text)} ${want ? 'lacks' : 'has'} ${scope}: ${s.join(' ')}`);
  }
}

test('edge cases', async () => {
  const toks = await tokenize(fs.readFileSync(path.join(__dirname, 'fixtures', `edge${N.EXT}`), 'utf8'));
  for (const t of toks) {
    if (t.line <= 5) assert.doesNotMatch(t.scopes.join(' '), /try|fallible/, `false positive on line ${t.line}: ${t.text}`);
  }
  // every code `?` per line, in order: F = fallible signature, T = try operator
  const want = {
    7: 'F', 8: 'T', 22: 'T', 23: 'T', 24: 'T', 31: 'T', 34: 'FF', 35: 'T', 38: 'F', 43: 'FF',
    47: 'F', 48: 'T', 52: 'F', 53: 'F', 58: 'T',
  };
  const got = {};
  for (const t of toks) {
    const sc = t.scopes.join(' ');
    if (t.text.trim() !== '?' || /string|comment/.test(sc)) continue;
    got[t.line] = (got[t.line] || '') + (sc.includes(FALLIBLE) ? 'F' : sc.includes(TRY) ? 'T' : '?');
  }
  for (const [line, w] of Object.entries(want)) assert.strictEqual(got[line], w, `line ${line}`);
  // ordinary Go tokens keep the Go grammar's scopes
  const cases = [
    [5, '?', 'string.quoted.rune.go'], [5, 'raw ?', 'string.quoted.raw.go'], [39, '1F', 'constant.numeric.hexadecimal.go'],
    [7, 'get', 'entity.name.function.go'], [7, 'User', 'entity.name.type.go'],
    [38, 'Insert', 'entity.name.function.go'], [43, 'Map', 'entity.name.function.go'], [47, 'Pop', 'entity.name.function.go'],
    [47, 'T', 'entity.name.type.go'], [52, 'string', 'storage.type.string.go'], [8, 'Get', 'entity.name.function.support.go'],
  ];
  for (const [line, text, scope, w = true] of cases) expectScope(toks, line, text, scope, w);
});

test('plain Go is colored exactly like the Go grammar', async () => {
  const vt = require('vscode-textmate');
  const onig = require('vscode-oniguruma');
  await onig.loadWASM(fs.readFileSync(require.resolve('vscode-oniguruma/release/onig.wasm')).buffer);
  const load = async file => {
    const raw = vt.parseRawGrammar(fs.readFileSync(file, 'utf8'), file);
    const reg = new vt.Registry({
      onigLib: Promise.resolve({ createOnigScanner: p => new onig.OnigScanner(p), createOnigString: s => new onig.OnigString(s) }),
      loadGrammar: async () => raw,
    });
    return reg.loadGrammar(raw.scopeName);
  };
  const syn = path.join(__dirname, '..', 'syntaxes');
  const goG = await load(path.join(syn, 'upstream', 'go.tmLanguage.json'));
  const qG = await load(path.join(syn, 'qgo.tmLanguage.json'));
  const run = (g, text) => {
    let st = vt.INITIAL;
    return text.split('\n').map(line => {
      const r = g.tokenizeLine(line, st);
      st = r.ruleStack;
      return r.tokens.map(t => `${t.startIndex}:${t.scopes.slice(1).join(' ')}`).join('|');
    });
  };
  const text = fs.readFileSync(path.join(__dirname, 'fixtures', 'plain.go'), 'utf8');
  const a = run(goG, text), b = run(qG, text);
  a.forEach((l, i) => assert.strictEqual(b[i], l, `plain.go:${i + 1}`));
});

test('qgo.tmLanguage.json is generated from the Go grammar', () => {
  const { execFileSync } = require('child_process');
  execFileSync(process.execPath, [path.join(__dirname, '..', 'syntaxes', 'build-grammar.js'), '--check']);
});

const examples = path.join(__dirname, '..', '..', '..', 'examples');
for (const name of fs.existsSync(examples) ? fs.readdirSync(examples) : []) {
  const file = path.join(examples, name, `main${N.EXT}`);
  if (!fs.existsSync(file)) continue;
  test(`every code ? in examples/${name} is try/fallible, none in strings/comments`, async () => {
    const toks = await tokenize(fs.readFileSync(file, 'utf8'));
    let n = 0;
    for (const t of toks) {
      if (!t.text.includes('?')) continue;
      const sc = t.scopes.join(' ');
      const inText = /comment|string/.test(sc);
      const tagged = sc.includes(TRY) || sc.includes(FALLIBLE);
      assert.notStrictEqual(inText, tagged, `examples/${name}:${t.line} ${JSON.stringify(t.text)} ${sc}`);
      if (tagged) n++;
    }
    assert.ok(n > 0);
  });
}

test('? or values', async () => {
  const src = fs.readFileSync(path.join(__dirname, 'fixtures', `edge${N.EXT}`), 'utf8');
  const toks = await tokenize(src);
  const lines = src.split('\n');
  const at = (needle) => lines.findIndex(l => l.includes(needle)) + 1;
  const OR = `keyword.control.try.or.${L}`;
  expectScope(toks, at('? or 8080'), 'or', OR);
  expectScope(toks, at('? "parse" or 1'), 'or', OR);
  expectScope(toks, at('? ErrBad or 2'), 'or', OR);
  expectScope(toks, at('? ErrBad or 2'), 'ErrBad', 'variable.other.go');
  // `or` with nothing after it is a sentinel named or, not the keyword
  expectScope(toks, lines.findIndex(l => l.trimEnd().endsWith('? or')) + 1, 'or', OR, false);
});
