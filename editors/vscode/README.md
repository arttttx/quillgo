# QuillGo for VS Code

Language support for QuillGo `.qgo` files, which are Go with a Rust-style `?` operator. The language itself is described in `README.md` at the QuillGo repo root.

## Features

- **Language server (default).** The extension starts `qgo lsp`, a proxy in front of gopls, through `vscode-languageclient`. It provides:
  - hover, completion and signature help
  - go to definition, type definition and implementation, and find references
  - document highlights, document symbols, rename and inlay hints
  - formatting with `qgo fmt` rules
  - diagnostics as you type, combining QuillGo's own errors with gopls's, mapped to exact source ranges

  gopls is located via the `qgo.goplsPath` setting, then `PATH`, then `$(go env GOPATH)/bin/gopls`. The user's `gopls` settings section is passed to it as initialization options.
  The server starts only once a `.qgo` file or a tagged `.go` file is opened. The extension activates for plain Go too, so that it can detect tagged files, but it does not spawn anything in a Go workspace that has no QuillGo files.
- **CLI fallback.** This mode is used when `qgo.lsp.enable` is `false`, when the server fails to start (for example, gopls is missing), or when the server keeps crashing and the client stops restarting it:
  - On open and save, the extension runs `qgo check -stdin <file>` in the file's directory and feeds it the editor buffer. qgo type-checks the whole package and reports every error. Each error goes to the file it belongs to, underlined from its exact column to the end of the token, and continuation lines such as `other declaration of X` become related information.
  - `qgo fmt -stdin` is registered as the document formatter.
- **Format on save** is on by default for `[qgo]`, in both modes. Turn it off with `"[qgo]": { "editor.formatOnSave": false }`.
- **`.go` files with `//go:build qgo`** (but not `!qgo`) may contain `?` syntax. While such a file is open, the extension switches its language id to `qgo`. It then gets the QuillGo grammar, the language server (or CLI diagnostics), formatting, and Run/Test. If the tag is removed, the file switches back to `go` on save. Ordinary `.go` files keep the language id `go` and are **never** sent to `qgo lsp` or `qgo check`, so the official Go extension keeps sole ownership of them.
- **Syntax highlighting.** A self-contained Go grammar (`source.qgo`) with extra scopes for the QuillGo syntax:

  | Syntax | Scope |
  |---|---|
  | postfix `?` (`f()?`, `return f()?`, `g(f()?)`) | `keyword.operator.try.qgo` + `keyword.control.flow.try.qgo` |
  | `?` after a parameter list (`func f()? T`, `type H func(int)? string`) | `storage.modifier.fallible.qgo` |
  | `f()? "context"` | `meta.handler.message.qgo string.quoted.double.handler.qgo` |
  | `f()? ErrX`, `f()? pkg.ErrX`, `f()? NewErr(...)` | `meta.handler.sentinel.qgo`, name `variable.other.constant.sentinel.qgo` |
  | `f()? { ... }` | `meta.block.match.qgo` |
  | match labels `ErrA, pkg.ErrB:` / `case ...:` / `default:` | `meta.match.label.qgo`, `keyword.control.match.{case,default}.qgo` |
  | the implicit `err` inside a match block | `variable.language.err.qgo` |

- **Snippets.**

  | Prefix | Expands to |
  |---|---|
  | `func?` | fallible func |
  | `func?2` | fallible func with two results |
  | `func?e` | fallible func with no results |
  | `meth?` | fallible method |
  | `main?` | `func main()? { ... }` |
  | `type?` | fallible func type |
  | `match?` / `trymatch` | `v := f()? { ... }` |
  | `trymsg` | `f()? "ctx"` |
  | `trywrap` | `f()? ErrX` |
  | `arm` | match-block label |

- **`.qgo-style.json`** gets completion and validation from a bundled JSON schema.
- **Commands.** All are under the `QuillGo:` prefix in the command palette, and most are also in the editor context menu:
  - **Generate Go** runs `qgo gen <file>`, which writes the generated file next to the source.
  - **Show generated Go** opens a read-only side view of `qgo gen -pretty -stdout`. If the buffer is saved, it runs on the real file, in its directory for module context. If the buffer is dirty, it runs on a temp copy of the buffer. The view refreshes on save.
  - **Backport to Go (preview)** opens a read-only side view of `qgo backport [-style S] <file>`. It saves the file first, because backport needs the package's types from disk.
  - **Backport to Go (write file)** runs `qgo backport -w [-style S] <file>` to write `foo.go`. If the file already exists, the extension asks first, and **Overwrite** reruns with `-f`.
  - **Run package** runs `qgo run .` and **Test package** runs `qgo test .`. Both open a terminal in the file's directory. The CLI itself is the terminal's process, so no shell quoting is involved: paths with spaces, quotes or `$` work in every shell. The terminal stays open after the program exits.
  - **Restart language server** stops the language server and starts it again.

## Porting Go to QuillGo

These commands wrap `qgo port`, which converts plain Go to QuillGo only where `go/types` proves the result is equivalent. Everything else stays ordinary Go, which is still valid QuillGo. Port reads types from disk, so the commands save dirty files first. Port skips generated files, cgo files, and files that already have `//go:build qgo`. The two file commands are available for plain `.go` editors through the editor context menu, the editor title overflow menu, and the command palette.

- **QuillGo: Port to QuillGo (preview)** runs `qgo port -stats <file>` in the file's directory. The result opens in a read-only side view with QuillGo highlighting. The stats line ("N of M error checks converted to ?, K functions became ? functions") appears as a notification, with the "kept as Go (reason)" breakdown in *Output → QuillGo*. If nothing in the file can be converted, you get "Nothing to convert: this file has no provable error propagation".
- **QuillGo: Port to QuillGo (write)** asks "Create foo.qgo and delete foo.go?" and offers two choices:
  - **Create foo.qgo, delete foo.go** runs `qgo port -stats -w -rm <file>`.
  - **Keep foo.go** runs the same command without `-rm`. Both files then declare the same things, so the package will not build until you remove one of them.

  If `foo.qgo` already exists, **Overwrite** reruns the command with `-f`. Afterwards `foo.qgo` opens, and the `foo.go` editor closes if the file was deleted.
- **QuillGo: Port package to QuillGo** is in the Explorer context menu on folders and `.go` files. On a folder it runs `qgo port -stats -w -rm ./...` there; on a file it ports that file's package. It **deletes the converted .go files**, so a modal first states how many `.go` files are in scope. If any package fails to check, nothing is written, and the diagnostics are shown in *Output → QuillGo*.
- **`qgo.port.mainPanic`** (default `false`) adds `-main=panic`, so `log.Fatal(err)` in `main`/`init` is converted to `func main()?` too. This changes behaviour: on error the program panics (stack trace, exit code 2, deferred functions run) instead of logging and exiting with code 1.

## Requirements

- **qgo.** Run `go install github.com/arttttx/quillgo/cmd/qgo@latest` (or `go install ./cmd/qgo` from a checkout). If the binary is not on `PATH`, set `qgo.path` to its location. Alternatively, set `"qgo.useGoRun": true`. The extension then builds qgo from the repo sources with `go build ./cmd/qgo` into its storage folder. It re-checks at most every 30 seconds, which is cheap thanks to the Go build cache. It finds the repo via `qgo.repoRoot`, then by walking up from the file, then in the workspace folders.
- **gopls**, for the language server: `go install golang.org/x/tools/gopls@latest`.

> **Do not add `-tags=qgo` to your global gopls settings** (`gopls.buildFlags`). `qgo lsp` injects the tag into its own gopls only. If the official Go extension's gopls also gets the tag, it will try to compile the `?`-syntax files and report errors in them.

## Settings

| Setting | Default | |
|---|---|---|
| `qgo.lsp.enable` | `true` | use `qgo lsp`; `false` selects CLI mode |
| `qgo.goplsPath` | `""` | gopls for `qgo lsp` (sent as the `qgo.goplsPath` initialization option) |
| `qgo.path` | `qgo` | qgo binary |
| `qgo.useGoRun` | `false` | build qgo from the repo sources instead |
| `qgo.repoRoot` | `""` | QuillGo repo root for `useGoRun` (supports `${workspaceFolder}`) |
| `qgo.goPath` | `go` | go binary for `useGoRun` |
| `qgo.diagnostics.enable` | `true` | CLI mode: check on open/save |
| `qgo.diagnostics.onChangeDelay` | `0` | CLI mode: if > 0, also check while typing after this many ms |
| `qgo.port.mainPanic` | `false` | `qgo port -main=panic`: also convert `log.Fatal(err)` in main/init (panics instead of exiting) |
| `qgo.backport.style` | `""` | `-style` for backport: `elegant`, `compact`, `classic`, or a JSON path. If empty, qgo uses `.qgo-style.json` (searched from the package directory up to the module root) or `elegant`. |

Changing `qgo.lsp.enable`, `qgo.path`, `qgo.useGoRun`, `qgo.goplsPath` or the `gopls` section restarts the server.

### Backport styles

`qgo backport -styles` prints the built-in styles. A `.qgo-style.json` overrides only the fields it sets:

```json
{ "extends": "classic", "errName": "e", "wrapFormat": "%s: %w", "mainHandler": "log.Fatal" }
```

The fields are `extends`, `errName`, `inlineIf`, `attachIf`, `blankBefore`, `blankAfter`, `returnDirect`, `wrapFormat` (one `%s` and one `%w`), `sentinelFormat` (two `%w`), `genericZero` (`"var"` or `"new"`), and `mainHandler` (`"panic"` or `"log.Fatal"`). Unknown fields are rejected by both qgo and the schema.

## Build and install

The extension is plain JavaScript, type-checked through JSDoc (`// @ts-check`). esbuild bundles `extension.js` and `lib/`, together with `vscode-languageclient`, into `dist/extension.js`, so the VSIX contains no `node_modules`. All dependency versions are pinned exactly in `package.json` and `package-lock.json`.

```sh
cd editors/vscode
npm ci                       # reproducible install from package-lock.json
npm run check                # eslint + tsc (JSDoc types) + node --test (parser, grammar)
npm run build                # -> dist/extension.js
npx @vscode/vsce package --no-dependencies --allow-missing-repository --skip-license
code --install-extension quillgo-0.5.0.vsix
```

`vsce package` runs `npm run build` itself (`vscode:prepublish`). `--no-dependencies` is needed because the dependencies are already in the bundle.

**Layout:**

| Path | Contents |
|---|---|
| `extension.js` | activation and event wiring |
| `lib/names.js` | every name of the language (id, extension, CLI, build tag, settings prefix) |
| `lib/cli.js` | runs the CLI: binary resolution (`useGoRun`), timeout, cancellation, output cap, kill on deactivate |
| `lib/docs.js` | which documents belong to the language; language-id switching for tagged `.go` files |
| `lib/parse.js` | CLI output parsing and build-tag detection (no `vscode` dependency) |
| `lib/diagnostics.js` | CLI-mode diagnostics (`check -stdin`) |
| `lib/format.js` | CLI-mode formatter (`fmt -stdin`) |
| `lib/lsp.js` | language client and LSP/CLI mode control |
| `lib/views.js` | read-only side views (one `TextDocumentContentProvider`) |
| `lib/commands/` | gen, backport, port, terminal commands |
| `test/` | `node --test`: parser unit tests and grammar tests (via `vscode-textmate`, over `test/fixtures` and the repo examples) |

**Development:** run `npm ci && npm run build` (or `npm run watch`). Then either symlink the folder or press F5 in this folder to launch an Extension Development Host. After editing, run "Developer: Reload Window".

```sh
ln -s "$PWD" ~/.vscode/extensions/quillgo-dev
```

## Making `?` stand out more

The try operator carries both `keyword.operator.try.qgo` and `keyword.control.flow.try.qgo`, so most themes color it like `return`. To make it louder, add a rule to your user settings:

```jsonc
"editor.tokenColorCustomizations": {
  "textMateRules": [
    { "scope": "keyword.operator.try.qgo", "settings": { "foreground": "#ff5f5f", "fontStyle": "bold" } },
    { "scope": "storage.modifier.fallible.qgo", "settings": { "foreground": "#ff9f43", "fontStyle": "bold" } },
    { "scope": "variable.language.err.qgo", "settings": { "fontStyle": "italic underline" } }
  ]
}
```

## Known limits

- Match-block labels are recognized only at the start of a line, at the block's own brace level. A `goto` label (`outer:`) written directly inside `? { }` is highlighted as a match label.
- In `if`/`for`/`switch`/`select` headers, `? {` is the statement body, not a match block. This mirrors the transpiler. The header region ends at the first `{` on the line.
- `err` gets `variable.language.err.qgo` anywhere inside a match block, even where user code shadows it.
- Parameter names and types are told apart by a heuristic. Result types are highlighted only for single-name results.
- In CLI mode, diagnostics for *other* files of the package come from their saved contents.
