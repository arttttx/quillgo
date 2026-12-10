// @ts-check
'use strict';
// Mode control: LSP mode (`<cli> lsp`, a gopls proxy, via vscode-languageclient)
// or CLI mode (CliDiagnostics + CliFormatter) as the fallback.
//
// * Started lazily, when the first document of this language shows up: the
//   extension also activates for plain Go (to detect tagged .go files) and must
//   not spawn a server + gopls in every Go workspace.
// * Mode changes are serialized, so rapid setting changes cannot start two
//   clients.
// * If the server keeps crashing and the client gives up, we fall back to CLI
//   mode instead of silently losing diagnostics.

const vscode = require('vscode');
const N = require('./names');
const cli = require('./cli');
const { hasQgoBuildTag } = require('./parse');
const { isLintable } = require('./docs');

/** @typedef {import('vscode-languageclient/node').LanguageClient} LanguageClient */
/** @typedef {import('vscode-languageclient/node').LanguageClientOptions} LanguageClientOptions */
/** @typedef {import('vscode-languageclient/node').ErrorHandler} ErrorHandler */

/** @type {typeof import('vscode-languageclient/node') | undefined} */
let lcModule;
/** Loaded lazily so CLI mode never touches the client library. */
function lc() {
  return lcModule || (lcModule = require('vscode-languageclient/node'));
}

/** Settings whose change requires restarting the server. */
const RESTART_SETTINGS = ['lsp.enable', 'path', 'useGoRun', 'repoRoot', 'goPath', 'goplsPath'].map(s => `${N.SECTION}.${s}`);

/**
 * Only documents of this language ever reach the server. The documentSelector
 * already restricts to the language id; this also covers an untagged .go file
 * that somehow carries it.
 * @param {vscode.TextDocument | undefined} doc
 */
function sendable(doc) {
  return !!doc && doc.uri.scheme === 'file' &&
    (doc.uri.fsPath.endsWith(N.EXT) || (doc.uri.fsPath.endsWith('.go') && hasQgoBuildTag(doc.getText())));
}

/**
 * The user's `gopls` section (normally owned by the Go extension), passed
 * through as gopls initializationOptions; the server adds the build tag.
 * @returns {Record<string, unknown>}
 */
function initializationOptions() {
  /** @type {Record<string, unknown>} */
  let section = {};
  try {
    section = JSON.parse(JSON.stringify(vscode.workspace.getConfiguration().get('gopls') || {}));
  } catch (_) { /* not serializable: ignore */ }
  const goplsPath = cli.cfg().get('goplsPath');
  if (goplsPath) section[`${N.SECTION}.goplsPath`] = goplsPath;
  return section;
}

class ModeController {
  /**
   * @param {object} deps
   * @param {import('./diagnostics').CliDiagnostics} deps.diagnostics
   * @param {import('./format').FormatterRegistration} deps.formatter
   * @param {vscode.OutputChannel} deps.lspOutput
   */
  constructor(deps) {
    this.diagnostics = deps.diagnostics;
    this.formatter = deps.formatter;
    this.lspOutput = deps.lspOutput;
    /** @type {LanguageClient | undefined} */
    this.client = undefined;
    this.lspActive = false;
    this.started = false;
    this.stopping = false;
    /** @type {Promise<void>} */
    this.queue = Promise.resolve();
  }

  /** Starts mode handling on the first document of this language. */
  ensureStarted() {
    if (this.started) return this.queue;
    this.started = true;
    return this.apply();
  }

  /** Re-evaluates the mode (serialized). */
  apply() {
    return this.serialize(() => this.applyNow());
  }

  /** Stops the server (if any) and re-evaluates the mode (serialized). */
  restart() {
    if (!this.started) return this.queue;
    return this.serialize(async () => {
      await this.stopClient();
      await this.applyNow();
    });
  }

  /** @param {() => Promise<void>} fn */
  serialize(fn) {
    this.queue = this.queue.then(fn, fn).catch(e => cli.log(`mode change failed: ${cli.errMessage(e)}`));
    return this.queue;
  }

  async applyNow() {
    const wantLsp = cli.cfg().get('lsp.enable') !== false;
    if (wantLsp && await this.startClient()) {
      this.setActive(true);
      this.formatter.unregister();
      this.diagnostics.clear();
    } else {
      if (!wantLsp) await this.stopClient();
      this.setActive(false);
      this.formatter.register();
      this.diagnostics.scheduleAll();
    }
  }

  /** @param {boolean} on */
  setActive(on) {
    this.lspActive = on;
    vscode.commands.executeCommand('setContext', `${N.SECTION}.lspActive`, on);
  }

  /** @returns {LanguageClientOptions} */
  clientOptions() {
    const skip = () => Promise.resolve();
    return {
      documentSelector: [{ scheme: 'file', language: N.LANG }],
      initializationOptions: initializationOptions(),
      outputChannel: this.lspOutput,
      revealOutputChannelOn: lc().RevealOutputChannelOn.Never,
      synchronize: { fileEvents: vscode.workspace.createFileSystemWatcher(`**/*${N.EXT}`) },
      middleware: {
        didOpen: (doc, next) => (sendable(doc) ? next(doc) : skip()),
        didChange: (e, next) => (sendable(e.document) ? next(e) : skip()),
        didSave: (doc, next) => (sendable(doc) ? next(doc) : skip()),
        // a .go file whose tag was just removed must still be closed on the server
        didClose: (doc, next) => (sendable(doc) || doc.languageId === N.LANG ? next(doc) : skip()),
        handleDiagnostics: (uri, diags, next) => {
          const d = uri.fsPath.endsWith('.go') && vscode.workspace.textDocuments.find(x => x.uri.toString() === uri.toString());
          next(uri, d && !sendable(d) ? [] : diags);
        },
      },
    };
  }

  /** @returns {Promise<boolean>} */
  async startClient() {
    if (this.client) return true;
    const first = vscode.workspace.textDocuments.find(isLintable);
    let bin;
    try {
      bin = await cli.binary(first?.uri.fsPath);
    } catch (e) {
      cli.log(`${N.CLI} lsp: ${cli.errMessage(e)}`);
      return false;
    }
    const L = lc();
    // The default handler (restart up to 4 times in 3 minutes) needs the
    // client instance, which needs the handler: hence the indirection.
    /** @type {{handler?: ErrorHandler}} */
    const fallback = {};
    /** @type {ErrorHandler} */
    const errorHandler = {
      error: (error, message, count) => /** @type {ErrorHandler} */ (fallback.handler).error(error, message, count),
      closed: async () => {
        const r = await /** @type {ErrorHandler} */ (fallback.handler).closed();
        if (r.action === L.CloseAction.DoNotRestart && !this.stopping) this.onGaveUp();
        return r;
      },
    };
    const client = new L.LanguageClient(N.LANG, `${N.DISPLAY} Language Server`,
      { command: bin, args: ['lsp'], transport: L.TransportKind.stdio },
      { ...this.clientOptions(), errorHandler });
    fallback.handler = client.createDefaultErrorHandler(4);
    this.client = client; // visible to stopClient() even while starting
    try {
      await client.start();
      return true;
    } catch (e) {
      cli.log(`${N.CLI} lsp failed to start: ${cli.errMessage(e)}`);
      await this.stopClient();
      const err = /** @type {NodeJS.ErrnoException} */ (e);
      if (err && err.code === 'ENOENT') {
        vscode.window.showWarningMessage(`${N.DISPLAY}: could not run "${bin}"; using CLI mode. Set "${N.SECTION}.path".`);
      } else {
        vscode.window.showWarningMessage(`${N.DISPLAY}: language server failed to start (${cli.errMessage(e)}). Using CLI diagnostics instead.`, 'Show Log')
          .then(p => p && this.lspOutput.show());
      }
      return false;
    }
  }

  /** The client stopped restarting a crashing server. */
  onGaveUp() {
    vscode.window.showWarningMessage(`${N.DISPLAY}: the language server keeps crashing; switched to CLI diagnostics. Use "Restart language server" to try again.`, 'Show Log')
      .then(p => p && this.lspOutput.show());
    this.serialize(async () => {
      await this.stopClient();
      this.setActive(false);
      this.formatter.register();
      this.diagnostics.scheduleAll();
    });
  }

  async stopClient() {
    const c = this.client;
    this.client = undefined;
    if (!c) return;
    this.stopping = true;
    try {
      await c.stop(2000);
    } catch (_) { /* already stopped / never started */ } finally {
      this.stopping = false;
    }
  }

  /** @param {vscode.ConfigurationChangeEvent} e */
  static needsRestart(e) {
    return RESTART_SETTINGS.some(s => e.affectsConfiguration(s)) || e.affectsConfiguration('gopls');
  }

  dispose() {
    return this.stopClient();
  }
}

module.exports = { ModeController, sendable, initializationOptions };
