#!/usr/bin/env node
'use strict';
// Builds syntaxes/qgo.tmLanguage.json from the Go grammar that ships with
// VS Code (syntaxes/upstream/go.tmLanguage.json, MIT, converted from
// https://github.com/worlpaker/go-syntax). QuillGo code is therefore colored
// exactly like Go; only the QuillGo additions get their own scopes:
//
//   func f()? T      `?` -> storage.modifier.fallible.qgo, T stays a Go type
//   x := f()?        `?` -> keyword.operator.try.qgo
//   f()? or 8080     `or` -> keyword.control.try.or.qgo
//
// Go scopes keep their `.go` suffix on purpose: themes then treat both
// languages the same. Run `npm run grammar` after updating the upstream copy.
//   node syntaxes/build-grammar.js          write qgo.tmLanguage.json
//   node syntaxes/build-grammar.js --check  exit 1 if it is stale
const fs = require('fs');
const path = require('path');

const dir = __dirname;
const upstream = JSON.parse(fs.readFileSync(path.join(dir, 'upstream', 'go.tmLanguage.json'), 'utf8'));
const out = path.join(dir, 'qgo.tmLanguage.json');

const TRY = 'keyword.operator.try.qgo keyword.control.flow.try.qgo';
const FALLIBLE = 'storage.modifier.fallible.qgo';
const OR = 'keyword.control.try.or.qgo';
// what can follow `or` (anything but the end of the statement)
const OR_VALUES = '(?=[ \\t]*[^\\s;)\\]},:/])';

const qgoRepository = {
  'qgo-fallible': {
    comment: 'QuillGo: `?` after a parameter list marks a fallible signature: func f()? T, interface methods, func types and literals',
    match: '(?<=\\))[ \\t]*(\\?)(?![.\\[(])(?=[ \\t]*(?:$|//|/\\*|\\{|\\(|\\[|\\*|<-|[A-Za-z_]))',
    captures: { 1: { name: FALLIBLE } },
  },
  'qgo-try': {
    patterns: [
      {
        comment: 'f()? or 8080: on error, return these values with the error',
        match: '(\\?)[ \\t]*(or)\\b' + OR_VALUES,
        captures: { 1: { name: TRY }, 2: { name: OR } },
      },
      {
        comment: 'f()? "context" [or v]: message wrap, colored as a Go string',
        match: '(\\?)[ \\t]*("(?:[^"\\\\]|\\\\.)*"|`[^`]*`)(?:[ \\t]+(or)\\b' + OR_VALUES + ')?',
        captures: {
          1: { name: TRY },
          2: { patterns: [{ include: '#string_literals' }, { include: '#raw_string_literals' }] },
          3: { name: OR },
        },
      },
      {
        comment: 'f()? ErrX or v / f()? pkg.NewErr(x) or v: the sentinel stays plain Go, `or` is a keyword',
        match: '(\\?)[ \\t]*([A-Za-z_][\\w.]*(?:\\([^()]*\\))?)[ \\t]+(or)\\b' + OR_VALUES,
        captures: { 1: { name: TRY }, 2: { patterns: [{ include: '#statements' }] }, 3: { name: OR } },
      },
      { comment: 'postfix error propagation', match: '\\?', name: TRY },
    ],
  },
};

// Rules whose parameter list may be followed by a fallible `?`.
const SIGNATURE_RULES = new Set(['function_declaration', 'functions', 'interface_variables_types', 'interface_variables_types_field']);

function isTextRule(rule) {
  const n = `${rule.name || ''} ${rule.contentName || ''}`;
  return /\b(string|comment)\./.test(n);
}

// patch walks the grammar: every patterns list of a non-string, non-comment
// rule starts with the QuillGo patterns; result-type lookbehinds `(?<=\))`
// also accept `)?`.
function patch(node, key, inText) {
  if (Array.isArray(node)) {
    node.forEach(n => patch(n, null, inText));
    return;
  }
  if (!node || typeof node !== 'object') return;
  const text = inText || isTextRule(node);
  for (const k of ['match', 'begin', 'end', 'while']) {
    if (typeof node[k] === 'string') node[k] = node[k].split('(?<=\\))').join('(?<=\\)|\\)\\?)(?![ \\t]*\\?)');
  }
  for (const [k, v] of Object.entries(node)) {
    if (k === 'captures' || k === 'beginCaptures' || k === 'endCaptures') {
      // captured text is tokenized in isolation; only fix the lookbehinds
      patch(v, k, true);
      continue;
    }
    patch(v, k, text);
  }
  if (Array.isArray(node.patterns) && !text) {
    const extra = [{ include: '#qgo-try' }];
    if (SIGNATURE_RULES.has(key)) extra.unshift({ include: '#qgo-fallible' });
    node.patterns.unshift(...extra);
  }
}

// Type declarations tokenize the whole type through captures: there a `?`
// after `)` can only be a fallible func type (type H func(int)? string).
const TYPE_RULES = new Set(['single_type', 'multi_types', 'struct_variables_types', 'struct_variable_types_fields_multi', 'interface_variables_types',
  'function_declaration', 'functions', 'function_param_types', 'generic_param_types']);
function addFallible(node) {
  if (Array.isArray(node)) return node.forEach(addFallible);
  if (!node || typeof node !== 'object') return;
  if (Array.isArray(node.patterns) && !isTextRule(node) && !node.patterns.some(p => p.include === '#qgo-fallible')) {
    node.patterns.unshift({ include: '#qgo-fallible' });
  }
  Object.values(node).forEach(addFallible);
}

// Repository rules that are only included from inside strings.
const IN_STRING_RULES = new Set(['string_placeholder', 'string_escaped_char']);

const g = JSON.parse(JSON.stringify(upstream));
for (const [name, rule] of Object.entries(g.repository)) patch(rule, name, IN_STRING_RULES.has(name));
for (const name of TYPE_RULES) addFallible(g.repository[name]);
g.patterns.unshift({ include: '#qgo-try' });
Object.assign(g.repository, qgoRepository);

g.name = 'QuillGo';
g.scopeName = 'source.qgo';
g.information_for_contributors = [
  'GENERATED by syntaxes/build-grammar.js from syntaxes/upstream/go.tmLanguage.json. Do not edit.',
  'The upstream Go grammar comes from VS Code (MIT), converted from https://github.com/worlpaker/go-syntax (MIT).',
];
const json = JSON.stringify(g, null, 2) + '\n';

if (process.argv.includes('--check')) {
  if (!fs.existsSync(out) || fs.readFileSync(out, 'utf8') !== json) {
    console.error('syntaxes/qgo.tmLanguage.json is stale: run npm run grammar');
    process.exit(1);
  }
  process.exit(0);
}
fs.writeFileSync(out, json);
