'use strict';
// Tokenizes text with the extension's grammar via vscode-textmate (dev dependency).
const fs = require('fs');
const path = require('path');
const vt = require('vscode-textmate');
const onig = require('vscode-oniguruma');

const GRAMMAR = path.join(__dirname, '..', 'syntaxes', 'qgo.tmLanguage.json');
let registry;

async function grammar() {
  if (!registry) {
    await onig.loadWASM(fs.readFileSync(require.resolve('vscode-oniguruma/release/onig.wasm')).buffer);
    registry = new vt.Registry({
      onigLib: Promise.resolve({ createOnigScanner: p => new onig.OnigScanner(p), createOnigString: s => new onig.OnigString(s) }),
      loadGrammar: async () => vt.parseRawGrammar(fs.readFileSync(GRAMMAR, 'utf8'), GRAMMAR),
    });
  }
  const scope = JSON.parse(fs.readFileSync(GRAMMAR, 'utf8')).scopeName;
  return registry.loadGrammar(scope);
}

/** @returns {Promise<{line:number, text:string, scopes:string[]}[]>} line is 1-based */
async function tokenize(text) {
  const g = await grammar();
  let state = vt.INITIAL;
  const out = [];
  text.split('\n').forEach((line, i) => {
    const r = g.tokenizeLine(line, state);
    for (const t of r.tokens) out.push({ line: i + 1, text: line.slice(t.startIndex, t.endIndex), scopes: t.scopes.slice(1) });
    state = r.ruleStack;
  });
  return out;
}

module.exports = { tokenize, GRAMMAR };
