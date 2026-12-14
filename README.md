<p align="center">
  <img src=".github/quillgo-icon.png" alt="QuillGo" width="120">
</p>

<h1 align="center">QuillGo</h1>

<p align="center">
  <b>Go, with a <code>?</code></b><br>
  Rust-style error propagation for Go. Everything else stays plain Go.
</p>

<p align="center">
  <a href="https://quillgo.xart.dev">Website</a> ·
  <a href="https://quillgo.xart.dev/#try">Try it in the browser</a> ·
  <a href="https://quillgo.xart.dev/philosophy.html">Philosophy</a>
</p>

---

QuillGo is a superset of Go with one addition: the postfix `?` operator. `qgo` translates it into ordinary, type-checked Go and builds it with the standard `go` toolchain. Compiler errors, panics and IDE hints point at your `.qgo` source, not at generated code.

```go
func loadConfig(path string)? Config {
	data := os.ReadFile(path)? "read config"
	port := strconv.Atoi(strings.TrimSpace(string(data)))?
	return Config{Port: port}
}

func main()? {
	cfg := loadConfig("app.cfg")?   // in main()? an error becomes a panic
	fmt.Println(cfg)
}
```

In plain Go the same code needs three `if err != nil` blocks.

## Why

- **Only one new operator.** Any Go file is already valid QuillGo. No new keywords, runtime or standard library.
- **Nothing is hidden at runtime.** The output is the Go you would have written by hand. `qgo backport` turns it back into idiomatic Go at any time.
- **Fewer tokens.** Code written with `?` is about 27% shorter in tokens than the equivalent idiomatic Go. That makes it cheaper for LLM agents to read and write.
- **Works with the whole Go toolchain.** `build`, `run`, `test`, `vet`, gopls-backed LSP, modules and mixed `.go`/`.qgo` packages.

## Installation

Requires Go 1.26+.

```sh
go install github.com/arttttx/quillgo/cmd/qgo@latest
```

## Quick start

```sh
mkdir hello && cd hello
go mod init hello
cat > main.qgo <<'EOF'
package main

import (
	"fmt"
	"os"
)

func main()? {
	data := os.ReadFile("hello.txt")?
	fmt.Print(string(data))
}
EOF
qgo run .
```

`qgo` mirrors the `go` command:

```sh
qgo build ./...           # like go build; .qgo files are fed in via go -overlay, nothing written to disk
qgo run ./cmd/app args
qgo test ./...            # foo_test.qgo and external x_test.qgo are supported
qgo vet ./...
qgo check ./...           # diagnostics only (CI, editors; -stdin for unsaved buffers)
qgo fmt ./...             # gofmt for .qgo (-l, -w, -stdin)
qgo gen [-pretty] ./pkg   # write the generated Go next to the source, for inspection
qgo backport ./pkg        # QuillGo -> idiomatic Go
qgo port ./...            # Go -> QuillGo, wherever provably equivalent
qgo mod tidy              # go mod tidy that sees imports in .qgo files
qgo lsp                   # language server (gopls proxy)
```

QuillGo and Go packages can import each other freely. Local qgo dependencies are transpiled in dependency order.

## Syntax

| QuillGo | Meaning |
|---|---|
| `func f()? T` / `func f()? (A, B)` / `func f()?` | returns `(T, error)` / `(A, B, error)` / `error` |
| `type H func(int)? string`, `interface{ Get(id)? User }` | the same in types and interfaces |
| `return x` | `return x, nil` |
| `return x, err` | full result list, returned as written (explicit error) |
| `v := f()?`, `v = f()?`, `var v T = f()?` | on error, return zero values and the error |
| `f()?` | discard results; qgo learns the result count from types |
| `return f()?` | return `f`'s values, or its error |
| `g(a(), f()?)`, `a()?.B()?.c`, `if f()? > 3 {` | `?` inside expressions; left-to-right evaluation order is preserved |
| `err?`, `errors.New("x")?` | return an error explicitly |
| `f()? "context"` | `fmt.Errorf("context: %w", err)` |
| `f()? ErrX` | `fmt.Errorf("%w: %w", ErrX, err)`, so both `errors.Is(err, ErrX)` and the cause match |
| `f()? or 8080`, `f()? "ctx" or -1, ""` | on error, return these values instead of zero values, plus the (wrapped) error. They are evaluated only on the error path |
| `f()? { ErrA, ErrB: ... default: ... }` | match with `errors.Is`; `err` is in scope; unmatched errors propagate |
| `func main()?` / `func init()?` | signature unchanged; an error calls `panic(err)` |

- **Zero values** come from the types: `0`, `""`, `nil`, `Config{}`, and `*new(T)` for type parameters.
- **Precedence:** `?` is postfix and binds tightest, so `!ok()?` means `!(ok()?)`.
- **Diagnostics** carry exact `.qgo` line and column, with no generated names:
  ```
  ? requires an error value, but strconv.Itoa(5) has type string
  assignment mismatch: 2 variables but strconv.Atoi(s)? returns 1 value
  ? on the right side of && would evaluate f() unconditionally
  ? cannot be applied to a defer call: its error would be lost
  ```

### The `qgo` build tag

`qgo` always sets the `qgo` build tag, so one package can mix:

- `main.qgo`: QuillGo source;
- `parse.go` with `//go:build qgo`: QuillGo syntax in a `.go` file. Plain `go build` skips it;
- `legacy.go` with `//go:build !qgo`: a fallback for plain `go build`;
- regular `.go` files.

There is also a compiler-plugin mode without the CLI: `go build -tags qgo -toolexec=qgo ./...`. The qgo version is part of the tool ID, so the build cache never serves stale objects.

## Backport: back to plain Go

`qgo backport` produces idiomatic, gofmt-ed Go that is ready to commit. It uses real `err` variables and `if err != nil`, and writes `var zero T` and proper imports. The output is always type-checked. Every test program behaves the same after backport in every style.

```sh
qgo backport ./pkg               # print
qgo backport -w ./pkg            # write foo.go next to foo.qgo (-f overwrite, -rm delete .qgo)
qgo backport -style classic ./pkg
qgo backport -styles             # built-in styles as JSON
```

```go
// QuillGo                              // qgo backport (elegant)
func load(path string)? Config {         func load(path string) (Config, error) {
	data := os.ReadFile(path)? "read"        data, err := os.ReadFile(path)
	port := strconv.Atoi(string(data))?      if err != nil {
	return Config{Port: port}                    return Config{}, fmt.Errorf("read: %w", err)
}                                            }

                                             port, err := strconv.Atoi(string(data))
                                             if err != nil {
                                                 return Config{}, err
                                             }

                                             return Config{Port: port}, nil
                                         }
```

Backport follows these Go idioms:

- `if err := f(); err != nil` for calls that return only an `error`.
- `return errors.New(...)` for error constructors.
- `return f()` for the last call in a function that returns only an `error`.
- Your own `err` is never shadowed. If you declare one, qgo's variables become `readFileErr` and so on.
- Intermediate values are named after the call, for example `strconv.Atoi` becomes `atoi` and `db.GetUser` becomes `user`.

**Styles.** The built-in styles are `elegant` (the default), `compact` and `classic`. To override fields, put a `.qgo-style.json` in the package directory or any parent up to the module root, or pass `-style=file.json`:

```json
{ "extends": "elegant", "errName": "e", "attachIf": false, "blankAfter": false }
```

| Field | Effect | elegant | compact | classic |
|---|---|---|---|---|
| `errName` | error variable name | `err` | `err` | `err` |
| `inlineIf` | `if err := f(); err != nil` for error-only calls | yes | yes | no |
| `attachIf` | assignment directly above `if err != nil` | yes | yes | yes |
| `blankBefore` | blank line before the check | no | no | yes |
| `blankAfter` | blank line after the check | yes | no | yes |
| `wrapFormat` | format for `? "msg"` | `%s: %w` | `%s: %w` | `%s: %w` |
| `sentinelFormat` | format for `? ErrX` | `%w: %w` | `%w: %w` | `%w: %w` |
| `returnDirect` | write `return f()?` as `return f()` (values not zeroed on error) | no | no | no |
| `genericZero` | `var zero T` or `*new(T)` | `var` | `var` | `var` |
| `mainHandler` | error in `main()?`: `panic` or `log.Fatal` | panic | panic | log.Fatal |

## Port: from Go to QuillGo

`qgo port` rewrites existing Go code into QuillGo. It converts only what `go/types` proves equivalent and leaves everything else as Go, which is still valid QuillGo. The result is checked by the QuillGo compiler before it is written.

```sh
qgo port ./...                 # print the result
qgo port -stats -w -rm ./...   # write foo.qgo in place of foo.go and print statistics
qgo port -main=panic ./cmd/app # also turn log.Fatal(err) in main into main()? (changes behavior to panic)
```

| Go | QuillGo | Condition |
|---|---|---|
| `x, err := f()` + `if err != nil { return <zeros>, err }` | `x := f()?` | zero values on error, `err` not read elsewhere |
| `if err := f(); err != nil { return …, err }` | `f()?` | |
| `return …, fmt.Errorf("msg: %w", err)` | `f()? "msg"` | no `%` verbs in the message |
| `return …, fmt.Errorf("%w: %w", ErrX, err)` | `f()? ErrX` | |
| `if errors.Is(err, A) { …; return }` … `return …, err` | `f()? { A: … }` | every branch ends in return/panic |
| `func f() (T, error)`, `return x, nil` | `func f()? T`, `return x` | unnamed results |
| `panic(err)` in `main` | `func main()?` | exactly the `main()?` semantics |
| `var zero T` … `return zero, err` | `f()?` | `zero` is never modified |
| `if err != nil { return -1, err }` | `f()? or -1` | values don't read `err` or what the call assigns |

These stay as Go: values that read `err` or the call's own results (`return n, err`), `err` used after the check (logging, retries, deferred closures), named results, custom error formats, and `log.Fatal` without `-main=panic`.

Comments on removed lines are moved, or the check is left untouched if they can't be. Imports, `var err error` and `var zero T` that become unused are removed.

Port is verified by round trips. After `backport → port` in every style, each test program builds and behaves the same. Port brings back 116 of 118 checks; the other two are not propagation. On `examples/bookshelf` it converts 93 of 93 candidates, and the tests pass.

## Editor support

- **`qgo lsp`**: a language server that proxies gopls. It covers both `.qgo` files and `.go` files with `//go:build qgo`, and provides:
  - hover, completion, go-to-definition and references across `.qgo`, `.go` and packages;
  - rename, signature help, inlay hints;
  - live diagnostics on unsaved buffers;
  - formatting.
- **VS Code extension** ([`editors/vscode`](editors/vscode)): syntax highlighting, snippets, an LSP client with a `qgo check` fallback, and Run/Test/Show generated/Backport commands. It also ships a JSON schema for `.qgo-style.json`.

  Install it (also works in Cursor and VSCodium):

  ```sh
  go install golang.org/x/tools/gopls@latest
  gh release download --repo arttttx/quillgo --pattern 'quillgo-*.vsix'   # or grab it from Releases
  code --install-extension quillgo-*.vsix
  ```

  Every extension version is published on [Releases](https://github.com/arttttx/quillgo/releases) as `quillgo-<version>.vsix`. To build it from source, run `cd editors/vscode && npm ci && npm run package`.

## AI agents and token savings

Without help, models write plain `if err != nil`, which is valid but saves nothing. [`skills/quillgo/SKILL.md`](skills/quillgo/SKILL.md) is a skill of about 900 tokens covering the syntax, semantics, compile errors and CLI. It uses the open Agent Skills format.

```sh
# Claude Code
/plugin install quillgo --marketplace arttttx/quillgo

# Codex, Cursor, Copilot, Gemini CLI, Windsurf, opencode, Zed (shared ~/.agents/skills)
mkdir -p ~/.agents/skills/quillgo && curl -fsSL \
  https://raw.githubusercontent.com/arttttx/quillgo/main/skills/quillgo/SKILL.md \
  -o ~/.agents/skills/quillgo/SKILL.md
```

See [`integrations/`](integrations) for every tool: per-agent paths, `gh skill install`, Cline, and `**/*.qgo` rule files for Cursor, Copilot, Windsurf, Cline, Kiro and `AGENTS.md`.

Measured with the o200k tokenizer as a proxy:

| Scenario | Savings |
|---|---|
| Code written with `?` vs. idiomatic Go (backport) | −27% tokens |
| Realistic web service (`examples/pingpong`) | −14% |
| Existing Go, ~1.8M lines from 29 projects, after `qgo port` | −0.5…−3% overall, −6…−14% in error-heavy files |
| Agent session incl. prompt caching and the skill | +0.5…+2.3% net typical, up to +7% on service code |

## Examples

- [`examples/basics`](examples/basics): every form of `?` in one file.
- [`examples/pingpong`](examples/pingpong): a small HTTP server with handlers and match blocks.
- [`examples/bookshelf`](examples/bookshelf): a production-style SQLite service (separate module) with migrations, transactions, middleware, RFC 7807 errors, graceful shutdown and table tests. Compared with its backport: −27% lines and none of the 53 `if err != nil` blocks.

## How it works

1. **Pass A.** Token-level transpilation without type information ([`transpile/transpile.go`](transpile/transpile.go)). Every source line stays on its line, and user code is annotated with `/*line*/` directives.
2. **Type check.** `go/types` runs on the generated code ([`transpile/pkg.go`](transpile/pkg.go)). It finds out how many values each `?` operand returns, checks that the last one is an `error`, and works out the zero values.
3. **Pass B.** Transpiles again with that information. A final type check maps any errors back to `.qgo` positions and strips internal names.
4. **Build.** `go build -overlay` (CLI) or input substitution for `compile` (toolexec).

## Limitations

- `?` is not allowed in `for` headers, in `else if` conditions, or on the right of `&&`/`||`, because it would change evaluation order there. qgo reports this explicitly.
- `?` functions cannot have named results, since the `error` result is implicit.
- `?` is not supported in cgo files.
- `nil` cannot be redeclared in QuillGo files, because the generated checks compare against it.
- Port only converts files for the current GOOS/GOARCH. Run it with other `GOOS`/`GOARCH` values to convert platform-specific files.
- A plain `go` run outside qgo does not see `.qgo` files. Nested `go` calls inside `qgo test`/`qgo run` do: qgo passes the overlay via `GOFLAGS`, and if a tested package imports `os/exec`, it transpiles every qgo package of the module first.
- The LSP does not yet support semanticTokens, codeAction or codeLens on qgo files.

## Development

```sh
go test ./...                                   # everything: behavior programs, errorcheck, backport, LSP with gopls, CLI
go test -short ./...                            # skip building programs
go test -run=NONE -fuzz=FuzzSource ./transpile  # fuzz the transpiler
go test -run=NONE -fuzz=FuzzFormat ./transpile  # fuzz qgo fmt
```

- **Behavior programs** ([`transpile/testdata/run`](transpile/testdata/run)) check themselves. They cover forms, zero values, hoisting, evaluation order, handlers, generics, control flow, lexing, CRLF and BOM, and are also run through `go vet`.
- **Errorcheck tests** ([`transpile/testdata/errors`](transpile/testdata/errors)) assert every message and column, and that no internal names leak.
- **Backport** has golden files and a behavioral equivalence check in every style.
- **The entire standard library** (~5,900 files) passes through the transpiler unchanged.
- **CLI and LSP integration tests** run against a real gopls.

### Browser playground

[`cmd/qgo-wasm`](cmd/qgo-wasm) is the real `qgo port` compiled to WebAssembly with standard-library type data. It powers the **Try now** playground on [quillgo.xart.dev](https://quillgo.xart.dev). Build it with `cmd/qgo-wasm/build.sh out/qgo-wasm.js`.

## License

[MIT](LICENSE)
