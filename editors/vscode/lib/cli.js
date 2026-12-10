// @ts-check
'use strict';
// Running the CLI: binary resolution (incl. `useGoRun`), a process runner with
// timeout / cancellation / output cap / UTF-8 safe decoding, and tracking of
// live child processes so they can be killed on deactivate.

const vscode = require('vscode');
const cp = require('child_process');
const fs = require('fs');
const os = require('os');
const path = require('path');
const N = require('./names');

/**
 * @typedef {object} RunResult
 * @property {number} code              exit code (-1 if it did not exit normally)
 * @property {string} stdout
 * @property {string} stderr
 * @property {{path: string, message?: string}} [spawnError]  executable not found
 * @property {boolean} [setupError]     could not even determine the executable
 * @property {boolean} [timedOut]
 * @property {boolean} [cancelled]
 * @property {boolean} [truncated]      output exceeded MAX_OUTPUT and the process was killed
 */

/**
 * @typedef {object} RunOptions
 * @property {string} [cwd]
 * @property {string} [stdin]
 * @property {number} [timeout]         milliseconds (default 120 s)
 * @property {vscode.CancellationToken} [token]
 * @property {boolean} [quiet]          do not echo stderr to the output channel
 */

const DEFAULT_TIMEOUT = 120_000;
const MAX_OUTPUT = 32 * 1024 * 1024; // per stream
const GO_RUN_REBUILD_MS = 30_000;

/** @type {vscode.OutputChannel | undefined} */
let output;
/** @type {string | undefined} */
let storageDir;
let warnedSpawn = false;
/** @type {{root: string, promise: Promise<string>, at: number} | null} */
let goRunBuild = null;
/** @type {Set<cp.ChildProcess>} */
const children = new Set();

/**
 * @param {vscode.OutputChannel} out
 * @param {string | undefined} storage
 */
function init(out, storage) {
  output = out;
  storageDir = storage;
}

/** @param {string} line */
function log(line) {
  if (output) output.appendLine(line);
}

function showOutput() {
  if (output) output.show(true);
}

/** @param {vscode.Uri} [scopeUri] */
function cfg(scopeUri) {
  return vscode.workspace.getConfiguration(N.SECTION, scopeUri);
}

/** Forget cached state that depends on settings (called on config changes). */
function resetCaches() {
  warnedSpawn = false;
  goRunBuild = null;
}

/**
 * The repo of this language (a directory containing cmd/<CLI>/main.go): the
 * `repoRoot` setting, else walking up from the file, else workspace folders.
 * @param {string} [fromPath]
 * @returns {string | null}
 */
function findRepoRoot(fromPath) {
  const ok = (/** @type {string} */ dir) => !!dir && fs.existsSync(path.join(dir, 'cmd', N.CLI, 'main.go'));
  const folders = vscode.workspace.workspaceFolders || [];
  const configured = cfg().get('repoRoot');
  if (typeof configured === 'string' && configured) {
    const folder = folders[0]?.uri.fsPath || '';
    const resolved = path.resolve(folder, configured.replace(/\$\{workspaceFolder\}/g, folder));
    if (ok(resolved)) return resolved;
  }
  if (fromPath) {
    for (let dir = path.dirname(fromPath); ; dir = path.dirname(dir)) {
      if (ok(dir)) return dir;
      if (path.dirname(dir) === dir) break;
    }
  }
  for (const f of folders) if (ok(f.uri.fsPath)) return f.uri.fsPath;
  return null;
}

/**
 * Path of the CLI executable. With `useGoRun` it is built from the repo
 * sources into the extension storage (`go build` is cached, so a rebuild
 * check every 30 s is cheap). A built binary is used instead of literal
 * `go run` because the CLI must run with cwd = the file's directory, which may
 * be outside the repo's module.
 * @param {string} [forPath]
 * @returns {Promise<string>}
 */
async function binary(forPath) {
  const c = cfg(forPath ? vscode.Uri.file(forPath) : undefined);
  if (!c.get('useGoRun')) return c.get('path') || N.CLI;
  const root = findRepoRoot(forPath);
  if (!root) {
    throw new Error(`${N.SECTION}.useGoRun is enabled but the ${N.DISPLAY} repo (cmd/${N.CLI}/main.go) was not found; set ${N.SECTION}.repoRoot.`);
  }
  if (!goRunBuild || goRunBuild.root !== root || Date.now() - goRunBuild.at > GO_RUN_REBUILD_MS) {
    const exe = path.join(storageDir || os.tmpdir(), process.platform === 'win32' ? `${N.CLI}.exe` : N.CLI);
    const go = c.get('goPath') || 'go';
    const promise = run(go, ['build', '-o', exe, `./cmd/${N.CLI}`], { cwd: root }).then(r => {
      if (r.spawnError) throw new Error(`could not run "${go}"`);
      if (r.code !== 0) throw new Error(`building ${N.CLI} failed:\n${r.stderr || r.stdout}`);
      return exe;
    });
    const entry = { root, promise, at: Date.now() };
    goRunBuild = entry;
    promise.catch(() => {
      if (goRunBuild === entry) goRunBuild = null;
    });
  }
  return goRunBuild.promise;
}

/**
 * Runs a process. Never rejects.
 * @param {string} cmd
 * @param {string[]} args
 * @param {RunOptions} [opts]
 * @returns {Promise<RunResult>}
 */
function run(cmd, args, opts = {}) {
  const { cwd, stdin, timeout = DEFAULT_TIMEOUT, token, quiet } = opts;
  return new Promise(resolve => {
    log(`$ ${[cmd, ...args].join(' ')}${cwd ? `   (cwd ${cwd})` : ''}${stdin !== undefined ? '   <stdin' : ''}`);
    // A missing cwd makes spawn fail with ENOENT for the *command*, which
    // would be misreported as "executable not found".
    if (cwd && !fs.existsSync(cwd)) {
      resolve({ code: -1, stdout: '', stderr: `${N.CLI}: directory does not exist: ${cwd}` });
      return;
    }
    if (token?.isCancellationRequested) {
      resolve({ code: -1, stdout: '', stderr: '', cancelled: true });
      return;
    }
    /** @type {cp.ChildProcessWithoutNullStreams} */
    let child;
    try {
      child = cp.spawn(cmd, args, { cwd, windowsHide: true });
    } catch (e) {
      resolve({ code: -1, stdout: '', stderr: errMessage(e), spawnError: { path: cmd, message: errMessage(e) } });
      return;
    }
    children.add(child);
    let stdout = '', stderr = '', done = false;
    /** @type {Partial<RunResult>} */
    const flags = {};
    const kill = (/** @type {keyof RunResult} */ why) => {
      if (done) return;
      Object.assign(flags, { [why]: true });
      child.kill();
    };
    const timer = setTimeout(() => kill('timedOut'), timeout);
    const sub = token?.onCancellationRequested(() => kill('cancelled'));
    const finish = (/** @type {RunResult} */ r) => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      sub?.dispose();
      children.delete(child);
      Object.assign(r, flags);
      if (r.timedOut) r.stderr += `\n${N.CLI}: timed out after ${Math.round(timeout / 1000)} s`;
      if (r.truncated) r.stderr += `\n${N.CLI}: output exceeded ${MAX_OUTPUT >> 20} MB, process killed`;
      if (!quiet && r.stderr.trim()) log(r.stderr.trimEnd());
      resolve(r);
    };
    // setEncoding uses a StringDecoder, so multi-byte UTF-8 characters split
    // across chunks are decoded correctly.
    child.stdout.setEncoding('utf8');
    child.stderr.setEncoding('utf8');
    child.stdout.on('data', d => {
      if (stdout.length + d.length > MAX_OUTPUT) kill('truncated');
      else stdout += d;
    });
    child.stderr.on('data', d => {
      if (stderr.length + d.length > MAX_OUTPUT) kill('truncated');
      else stderr += d;
    });
    child.on('error', (/** @type {NodeJS.ErrnoException} */ e) => finish({
      code: -1, stdout, stderr: errMessage(e),
      spawnError: e.code === 'ENOENT' ? { path: cmd, message: e.message } : undefined,
    }));
    child.on('close', code => finish({ code: code === null ? -1 : code, stdout, stderr }));
    child.stdin.on('error', () => { /* the process may exit before reading stdin */ });
    child.stdin.end(stdin === undefined ? undefined : stdin);
  });
}

/**
 * Runs the CLI with the given arguments.
 * @param {string[]} args
 * @param {string | undefined} forPath  file the command is about (for settings scope / repo lookup)
 * @param {RunOptions} [opts]
 * @returns {Promise<RunResult>}
 */
async function qgo(args, forPath, opts) {
  let bin;
  try {
    bin = await binary(forPath);
  } catch (e) {
    log(`${N.CLI}: ${errMessage(e)}`);
    return { code: -1, stdout: '', stderr: `${N.CLI}: ${errMessage(e)}`, setupError: true };
  }
  const r = await run(bin, args, opts);
  reportSpawnError(r);
  return r;
}

/**
 * Like qgo(), with a cancellable progress notification.
 * @param {string} title
 * @param {string[]} args
 * @param {string | undefined} forPath
 * @param {RunOptions} [opts]
 * @returns {Promise<RunResult>}
 */
function qgoWithProgress(title, args, forPath, opts = {}) {
  return Promise.resolve(vscode.window.withProgress(
    { location: vscode.ProgressLocation.Notification, title: `${N.DISPLAY}: ${title}`, cancellable: true },
    (_progress, token) => qgo(args, forPath, { ...opts, token })
  ));
}

/** @param {RunResult} res */
function reportSpawnError(res) {
  if (!res.spawnError || warnedSpawn) return;
  warnedSpawn = true;
  vscode.window
    .showWarningMessage(
      `${N.DISPLAY}: could not run "${res.spawnError.path}". Install it (go install ./cmd/${N.CLI} in the ${N.DISPLAY} repo), set "${N.SECTION}.path", or enable "${N.SECTION}.useGoRun".`,
      'Open Settings'
    )
    .then(pick => pick && vscode.commands.executeCommand('workbench.action.openSettings', N.SECTION));
}

/** True if the run never produced a meaningful answer (nothing to report). @param {RunResult} res */
function failedToRun(res) {
  return !!(res.spawnError || res.setupError || res.cancelled);
}

/** First non-empty line of stderr, else stdout. @param {RunResult} res */
function firstLine(res) {
  return `${res.stderr || ''}\n${res.stdout || ''}`.trim().split('\n')[0] || '';
}

/** @param {unknown} e */
function errMessage(e) {
  return e instanceof Error ? e.message : String(e);
}

/** Kills every running child process (deactivate). */
function killAll() {
  for (const c of children) {
    try {
      c.kill();
    } catch (_) { /* already gone */ }
  }
  children.clear();
}

module.exports = {
  init, log, showOutput, cfg, resetCaches, findRepoRoot, binary, run, qgo, qgoWithProgress,
  failedToRun, firstLine, errMessage, killAll,
};
