// @ts-check
'use strict';
// QuillGo VS Code extension: activation and event wiring. Bundled by esbuild
// into dist/extension.js. Names of the language live in lib/names.js.
//
// Modules:
//   lib/cli.js          running the CLI (binary resolution, process runner)
//   lib/docs.js         which documents belong to the language; language-id switching
//   lib/parse.js        CLI output parsing, build-tag detection (no vscode dependency)
//   lib/diagnostics.js  CLI-mode diagnostics (`check -stdin`)
//   lib/format.js       CLI-mode formatter (`fmt -stdin`)
//   lib/lsp.js          LSP client and LSP/CLI mode control
//   lib/views.js        read-only side views
//   lib/commands/*.js   commands
//
// Tagged .go files (`//go:build <tag>`) are switched to the language id of
// this extension while open, so the LSP client (documentSelector: that
// language only) gets them and the official Go extension does not. Untagged
// .go files keep language id `go` and are never sent to the CLI or server.

const vscode = require('vscode');
const fs = require('fs');
const N = require('./lib/names');
const cli = require('./lib/cli');
const { isLintable, isPortableGo, syncLanguage } = require('./lib/docs');
const { CliDiagnostics } = require('./lib/diagnostics');
const { FormatterRegistration } = require('./lib/format');
const { ModeController } = require('./lib/lsp');
const { Views, SCHEME } = require('./lib/views');
const { registerAll } = require('./lib/commands');

/** @type {ModeController | undefined} */
let modes;

/** @param {vscode.ExtensionContext} context */
async function activate(context) {
  const storageDir = context.globalStorageUri?.fsPath;
  if (storageDir) fs.mkdirSync(storageDir, { recursive: true });
  const output = vscode.window.createOutputChannel(N.DISPLAY);
  const lspOutput = vscode.window.createOutputChannel(`${N.DISPLAY} Language Server`);
  cli.init(output, storageDir);

  const diagnostics = new CliDiagnostics(() => !!modes && modes.started && !modes.lspActive);
  const formatter = new FormatterRegistration();
  const views = new Views();
  modes = new ModeController({ diagnostics, formatter, lspOutput });
  const m = modes;

  const updatePortContext = () =>
    vscode.commands.executeCommand('setContext', `${N.SECTION}.portable`, isPortableGo(vscode.window.activeTextEditor?.document));

  /** A document of this language appeared: start mode handling, lint in CLI mode. @param {vscode.TextDocument} doc */
  const onLanguageDoc = doc => {
    if (!isLintable(doc)) return;
    if (!m.started) m.ensureStarted(); // CLI mode lints everything open once it is chosen
    else if (!m.lspActive) diagnostics.schedule(doc, 0);
  };

  context.subscriptions.push(
    output,
    lspOutput,
    diagnostics,
    formatter,
    views,
    { dispose: () => cli.killAll() },
    vscode.workspace.registerTextDocumentContentProvider(SCHEME, views),
    ...registerAll({ views, diagnostics, modes: m }),
    vscode.window.onDidChangeActiveTextEditor(updatePortContext),
    vscode.workspace.onDidOpenTextDocument(async doc => {
      // Switching the language id closes and reopens the document; the
      // reopened one comes back through this handler, so only act on documents
      // that are already in their final language.
      const synced = await syncLanguage(doc);
      if (synced === doc || synced.languageId === doc.languageId) onLanguageDoc(synced);
    }),
    vscode.workspace.onDidSaveTextDocument(async doc => {
      const synced = await syncLanguage(doc);
      updatePortContext();
      if (synced !== doc && synced.languageId !== doc.languageId) return; // reopened: handled by onDidOpen
      if (!isLintable(synced)) return;
      onLanguageDoc(synced);
      views.refreshFor(synced);
    }),
    vscode.workspace.onDidChangeTextDocument(e => {
      if (e.contentChanges.length === 0 || !m.started || m.lspActive || !isLintable(e.document)) return;
      const delay = cli.cfg(e.document.uri).get('diagnostics.onChangeDelay');
      if (typeof delay === 'number' && delay > 0) diagnostics.schedule(e.document, delay);
    }),
    vscode.workspace.onDidCloseTextDocument(doc => diagnostics.onClose(doc)),
    vscode.workspace.onDidChangeConfiguration(e => {
      if (!e.affectsConfiguration(N.SECTION) && !e.affectsConfiguration('gopls')) return;
      cli.resetCaches();
      if (ModeController.needsRestart(e)) {
        m.restart();
      } else if (m.started && !m.lspActive) {
        if (e.affectsConfiguration(`${N.SECTION}.diagnostics.enable`) && !cli.cfg().get('diagnostics.enable')) diagnostics.clear();
        else diagnostics.scheduleAll();
      }
    }),
  );

  for (const d of vscode.workspace.textDocuments) {
    const synced = await syncLanguage(d);
    if (isLintable(synced)) m.ensureStarted();
  }
  updatePortContext();
  await m.queue;
}

async function deactivate() {
  cli.killAll();
  if (modes) await modes.dispose();
}

module.exports = { activate, deactivate };
