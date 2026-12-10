// @ts-check
'use strict';
// "Port to <lang>": convert plain Go where it is provably equivalent.
// Preview (read-only view), write one file (with or without deleting the .go),
// and port a whole package / tree from the explorer.

const vscode = require('vscode');
const fs = require('fs');
const path = require('path');
const N = require('../names');
const cli = require('../cli');
const { hasQgoBuildTag, isGeneratedGo } = require('../parse');
const { docFromArg, isPortableGo, saveIfDirty, closeEditorsFor, plural } = require('../docs');
const { failureText } = require('../views');

/** @typedef {import('./index').Context} Context */
/** @typedef {import('../cli').RunResult} RunResult */

const NOTHING_TO_PORT = 'Nothing to convert: this file has no provable error propagation';
const SKIP_DIRS = new Set(['vendor', 'testdata', 'node_modules']);

/** @param {vscode.Uri} scope */
function portFlags(scope) {
  return cli.cfg(scope).get('port.mainPanic') ? ['-main=panic'] : [];
}

/**
 * Splits port's stderr into the stats block and everything else.
 * @param {string} stderr
 */
function splitPortStderr(stderr) {
  /** @type {string[]} */
  const stats = [];
  /** @type {string[]} */
  const other = [];
  let inStats = false;
  for (const line of String(stderr || '').split(/\r?\n/)) {
    if (!line.trim()) continue;
    if (line.startsWith(`${N.CLI} port:`)) {
      inStats = true;
      stats.push(line);
    } else if (inStats && /^\s+kept as Go/.test(line)) {
      stats.push(line.trim());
    } else {
      inStats = false;
      other.push(line);
    }
  }
  return { stats, other };
}

/**
 * .go files `port` may replace under dir: skips vendor/testdata/hidden/_-dirs,
 * generated files, files already tagged for this language and generated names.
 * @param {string} dir
 * @param {boolean} recursive
 */
function countPortableGoFiles(dir, recursive) {
  let n = 0;
  const walk = (/** @type {string} */ d) => {
    let entries = /** @type {fs.Dirent[]} */ ([]);
    try {
      entries = fs.readdirSync(d, { withFileTypes: true });
    } catch (_) {
      return;
    }
    for (const e of entries) {
      const p = path.join(d, e.name);
      if (e.isDirectory()) {
        if (recursive && !/^[._]/.test(e.name) && !SKIP_DIRS.has(e.name)) walk(p);
        continue;
      }
      if (!e.isFile() || !e.name.endsWith('.go') || e.name.endsWith(`${N.EXT}.go`) || e.name.endsWith(`_${N.LANG}_test.go`)) continue;
      let text = '';
      try {
        text = fs.readFileSync(p, 'utf8');
      } catch (_) {
        continue;
      }
      if (!hasQgoBuildTag(text) && !isGeneratedGo(text)) n++;
    }
  };
  walk(dir);
  return n;
}

/**
 * @param {string} title
 * @param {RunResult} res
 */
function logResult(title, res) {
  cli.log(`--- ${title}`);
  if (res.stdout.trim()) cli.log(res.stdout.trimEnd());
}

/** @param {string[]} stats @param {string} prefix */
async function showStats(stats, prefix) {
  if (!stats.length) return;
  const pick = await vscode.window.showInformationMessage(
    `${N.DISPLAY}: ${prefix}${stats[0].replace(`${N.CLI} port: `, '')}`, ...(stats.length > 1 ? ['Details'] : []));
  if (pick) cli.showOutput();
}

/** @param {RunResult} res @param {string[]} other @param {string} [extra] */
function showFailure(res, other, extra = '') {
  vscode.window.showErrorMessage(`${N.DISPLAY}: ${N.CLI} port failed${extra}: ${other[0] || cli.firstLine(res)}`, 'Show Output')
    .then(p => p && cli.showOutput());
}

/**
 * `port -stats [flags] <target>` in cwd (default: the target's directory).
 * @param {string} target  file, "." or "./..."
 * @param {string[]} flags
 * @param {{cwd?: string, progress?: string}} [opts]
 */
function runPort(target, flags, opts = {}) {
  const cwd = opts.cwd || path.dirname(target);
  const abs = path.resolve(cwd, target);
  const args = ['port', '-stats', ...portFlags(vscode.Uri.file(abs)), ...flags, target];
  return opts.progress ? cli.qgoWithProgress(opts.progress, args, abs, { cwd }) : cli.qgo(args, abs, { cwd });
}

/** @param {Context} ctx */
function register(ctx) {
  ctx.views.define('port', {
    suffix: `.port-preview${N.EXT}`,
    language: N.LANG,
    compute: async doc => {
      const res = await runPort(doc.uri.fsPath, []);
      if (res.code === 0) return res.stdout || `// ${NOTHING_TO_PORT}\n`;
      return failureText(`${N.CLI} port`, doc.uri.fsPath, res.stderr);
    },
  });

  const portableDoc = (/** @type {unknown} */ arg) => docFromArg(arg, isPortableGo, 'a plain (untagged, non-generated) .go file');

  /** @param {unknown} arg */
  async function preview(arg) {
    const doc = await portableDoc(arg);
    if (!doc || !await saveIfDirty(doc)) return;
    const file = doc.uri.fsPath;
    const res = await runPort(file, [], { progress: `port ${path.basename(file)}` });
    logResult(`${N.CLI} port ${path.basename(file)}`, res);
    if (cli.failedToRun(res)) return;
    const { stats, other } = splitPortStderr(res.stderr);
    if (res.code !== 0) return showFailure(res, other);
    if (!res.stdout.trim()) {
      vscode.window.showInformationMessage(NOTHING_TO_PORT);
      return;
    }
    await ctx.views.open(doc, 'port', res.stdout);
    showStats(stats, '');
  }

  /** @param {unknown} arg */
  async function write(arg) {
    const doc = await portableDoc(arg);
    if (!doc || !await saveIfDirty(doc)) return;
    const file = doc.uri.fsPath;
    const base = path.basename(file);
    const dst = file.slice(0, -'.go'.length) + N.EXT;
    const dstBase = path.basename(dst);
    const DELETE = `Create ${dstBase}, delete ${base}`;
    const KEEP = `Keep ${base}`;
    const choice = await vscode.window.showWarningMessage(`Create ${dstBase} and delete ${base}?`, {
      modal: true,
      detail: `${N.CLI} port converts provable error propagation in ${base} to ${N.DISPLAY}. With "${KEEP}" both files stay and declare the same things, so you have to remove ${base} yourself before the package builds.`,
    }, DELETE, KEEP);
    if (!choice) return;
    const rm = choice === DELETE;
    const flags = ['-w', ...(rm ? ['-rm'] : [])];
    const progress = `port ${base}`;
    let res = await runPort(file, flags, { progress });
    if (res.code !== 0 && /already exists/.test(res.stderr)) {
      const pick = await vscode.window.showWarningMessage(`${N.DISPLAY}: ${dstBase} already exists.`, { modal: true }, 'Overwrite');
      if (pick !== 'Overwrite') return;
      res = await runPort(file, [...flags, '-f'], { progress });
    }
    logResult(`${N.CLI} port ${flags.join(' ')} ${base}`, res);
    if (cli.failedToRun(res)) return;
    const { stats, other } = splitPortStderr(res.stderr);
    if (res.code !== 0) return showFailure(res, other);
    if (!fs.existsSync(dst)) {
      vscode.window.showInformationMessage(NOTHING_TO_PORT);
      return;
    }
    if (rm && !fs.existsSync(file)) await closeEditorsFor(doc.uri);
    await vscode.window.showTextDocument(vscode.Uri.file(dst), { preview: false });
    if (!rm && other.length) vscode.window.showWarningMessage(`${N.DISPLAY}: ${other.join(' ').replace(/^\S+: note: /, '')}`);
    showStats(stats, `wrote ${dstBase}. `);
  }

  /** @param {unknown} arg */
  async function portPackage(arg) {
    const target = arg instanceof vscode.Uri && arg.scheme === 'file' ? arg.fsPath
      : vscode.window.activeTextEditor?.document.uri.scheme === 'file' ? vscode.window.activeTextEditor.document.uri.fsPath : undefined;
    if (!target || !fs.existsSync(target)) {
      vscode.window.showErrorMessage(`${N.DISPLAY}: select a folder or a .go file.`);
      return;
    }
    const recursive = fs.statSync(target).isDirectory();
    const dir = recursive ? target : path.dirname(target);
    const count = countPortableGoFiles(dir, recursive);
    if (count === 0) {
      vscode.window.showInformationMessage(`${N.DISPLAY}: no .go files to port in ${path.basename(dir)}.`);
      return;
    }
    for (const d of vscode.workspace.textDocuments) {
      const p = d.uri.fsPath;
      const inScope = recursive ? p.startsWith(dir + path.sep) : path.dirname(p) === dir;
      if (d.isDirty && d.uri.scheme === 'file' && p.endsWith('.go') && inScope && !await saveIfDirty(d)) return;
    }
    const files = plural(count, '.go file');
    const scope = recursive ? `${path.basename(dir)}/... (${files} in scope)` : `package ${path.basename(dir)} (${files})`;
    const panicNote = portFlags(vscode.Uri.file(dir)).length
      ? ` log.Fatal(err) in main/init is converted too (${N.SECTION}.port.mainPanic): the program panics instead of exiting.` : '';
    const ok = await vscode.window.showWarningMessage(`Port ${scope} to ${N.DISPLAY}?`, {
      modal: true,
      detail: `Every .go file with convertible error handling is replaced by a ${N.EXT} file and the .go file is DELETED (${N.CLI} port -w -rm). Nothing is written if any package fails to check.${panicNote}`,
    }, 'Port and delete .go files');
    if (!ok) return;
    const pattern = recursive ? './...' : '.';
    const res = await runPort(pattern, ['-w', '-rm'], { cwd: dir, progress: `port ${path.basename(dir)}` });
    logResult(`${N.CLI} port -stats -w -rm ${pattern}   (cwd ${dir})`, res);
    if (cli.failedToRun(res)) return;
    const { stats, other } = splitPortStderr(res.stderr);
    if (res.code !== 0) {
      cli.showOutput();
      return showFailure(res, other, ', nothing was written');
    }
    const written = res.stdout.split(/\r?\n/).map(l => l.trim()).filter(l => l.endsWith(N.EXT));
    for (const w of written) {
      const src = path.resolve(dir, w).slice(0, -N.EXT.length) + '.go';
      if (!fs.existsSync(src)) await closeEditorsFor(vscode.Uri.file(src));
    }
    if (!written.length) {
      vscode.window.showInformationMessage(`${N.DISPLAY}: nothing to convert in ${path.basename(dir)}.`);
      return;
    }
    showStats(stats, `ported ${plural(written.length, 'file')}. `);
  }

  return [
    vscode.commands.registerCommand(`${N.SECTION}.portPreview`, preview),
    vscode.commands.registerCommand(`${N.SECTION}.portWrite`, write),
    vscode.commands.registerCommand(`${N.SECTION}.portPackage`, portPackage),
  ];
}

module.exports = { register, splitPortStderr, countPortableGoFiles, NOTHING_TO_PORT };
