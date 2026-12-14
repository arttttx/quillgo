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
    if (t.line <= 5) assert.doesNotMatch(t.scopes.join(' '), /try|fallible|handler/, `false positive on line ${t.line}: ${t.text}`);
  }
  const cases = [
    [7, '?', FALLIBLE], [8, '?', TRY], [9, 'ErrNoRows', `variable.other.constant.sentinel.${L}`],
    [11, 'case', `keyword.control.match.case.${L}`], [11, 'ErrTxDone', `variable.other.constant.sentinel.${L}`],
    [12, 'err', `variable.language.err.${L}`], [13, 'NewErr', `meta.match.label.${L}`],
    [14, 'err', `variable.language.err.${L}`], [15, 'err', `variable.language.err.${L}`],
    [17, 'Name', `meta.match.label.${L}`, false], [19, 'default', `keyword.control.match.default.${L}`],
    [20, 'err', `variable.language.err.${L}`], [21, '}', `punctuation.definition.block.match.end.${L}`],
    [22, 'ErrLoad', `variable.other.constant.sentinel.${L}`], [22, 'pkg', `entity.name.namespace.${L}`],
    [22, 'v', `meta.block.match.${L}`, false], [23, 'NewErr', `variable.other.constant.sentinel.${L}`],
    [24, '?', TRY], [24, '{', `meta.block.match.${L}`, false],
    [28, 'default', `keyword.control.match.default.${L}`, false], [29, 'err', `variable.language.err.${L}`, false],
    [31, '?', TRY], [34, '?', FALLIBLE], [35, '?', TRY], [38, 'Insert', `entity.name.function.${L}`], [38, '?', FALLIBLE],
    [5, '?', `string.quoted.rune.${L}`], [5, 'raw ?', `string.quoted.raw.${L}`], [39, '0o644', `constant.numeric.octal.${L}`],
    // generics
    [43, 'Map', `entity.name.function.${L}`], [43, 'any', `meta.type.parameters.${L}`],
    [47, 'Pop', `entity.name.function.${L}`], [47, '?', FALLIBLE], [48, '?', TRY],
    // interface methods
    [52, 'Get', `entity.name.function.${L}`], [52, '?', FALLIBLE], [52, 'string', `meta.function.result.${L}`],
    [53, '?', FALLIBLE], [55, '}', `punctuation.definition.block.end.bracket.curly.${L}`],
    [58, '?', TRY],
  ];
  for (const [line, text, scope, want = true] of cases) expectScope(toks, line, text, scope, want);
  // generic signature: both ? are fallible (inner func type and outer), the last U is the result type
  const q43 = scopesAt(toks, 43, '?');
  assert.strictEqual(q43.length, 2);
  for (const s of q43) assert.ok(s.includes(FALLIBLE), s.join(' '));
  const u43 = scopesAt(toks, 43, 'U');
  assert.ok(u43[u43.length - 1].includes(`meta.function.result.${L}`), u43[u43.length - 1].join(' '));
  // interface method results must not be taken for sentinel handlers
  expectScope(toks, 52, 'string', `meta.handler.sentinel.${L}`, false);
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
  expectScope(toks, at('? ErrBad or 2'), 'ErrBad', `variable.other.constant.sentinel.${L}`);
  // `or` with nothing after it is a sentinel named or, not the keyword
  expectScope(toks, lines.findIndex(l => l.trimEnd().endsWith('? or')) + 1, 'or', OR, false);
});
