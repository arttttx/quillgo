---
name: quillgo
description: "Write, edit and check QuillGo code (.qgo files, or .go files with //go:build qgo): Go plus the ? error-propagation operator. Use whenever a repo contains .qgo files or `qgo` commands."
---

# QuillGo (.qgo) = Go + `?`

All valid Go is valid QuillGo. Add only what is described here.

## Fallible functions
`func f(a A)? T {` means `(T, error)`; `? (A, B)` means `(A, B, error)`; a bare `?` means `error`.
Inside such a function:
- `return v` returns `v, nil`, even if `v` is `nil` or an `error` (`func f()? any { return nil }` is `nil, nil`). A bare return, or falling off the end, returns `nil`.
- `return v, err` (one value more than T) is returned as written. Use it for explicit errors.
- On error, `?` returns zero values for every result. Partial results are discarded.

## The `?` operator (postfix, binds tighter than unary operators)
```go
data := os.ReadFile(p)?          // x, err := ...; if err != nil { return zero, err }
os.Remove(p)?                    // works for error-only AND (T, error) calls
n := strconv.Atoi(s)? + 1        // usable inside expressions (hoisted, order preserved)
u := db.Get(id)?.Name            // chaining
return parse(s)?                 // value is returned, error is propagated
errors.New("bad input")?         // return an error explicitly
```
Handlers (placed after `?`):
```go
cfg := load(p)? "load config"    // fmt.Errorf("load config: %w", err)
row := q.Scan()? ErrDB           // fmt.Errorf("%w: %w", ErrDB, err); errors.Is works for both
n := strconv.Atoi(s)? or 8080       // on error: return 8080, err (values instead of zeros)
n := strconv.Atoi(s)? "port" or -1  // handlers combine with or; or values must not use err
user := db.Get(id)? {            // only at the end of a statement
sql.ErrNoRows:                   // errors.Is; several labels allowed: A, B:
	return nil, ErrNotFound
default:                         // optional; without it the error propagates
	log.Print(err)               // `err` is the caught error
	return nil, err
}                                // a branch without return = error handled, continue
```
`func main()? {` / `func init()? {`: the signature stays the same and any `?` error panics.
Interfaces and func types work too: `Get(id int)? User`, `type H func(r *R)?`.

## Not allowed (compile errors)
- `?` in a function without `?` in its signature, or at package level
- `?` in a `for` clause, in an `else if` condition, or right of `&&`/`||`
- `defer f()?` / `go f()?` (the error would be lost; use a closure)
- named results in `?` functions; identifiers starting with `__qgo`; redeclaring `nil`
- `? {...}` or `? or ...` inside an expression or an if/switch header; `? or` in main()?
- `?` on a value that is not an error, or on a call whose last result is not `error`

## Files and tools
- No `qgo` on PATH? `go install github.com/arttttx/quillgo/cmd/qgo@latest` (Go 1.26+).
- `.go` files with `//go:build qgo` may use `?`; files with `//go:build !qgo` are plain-Go fallbacks.
- `qgo check ./...` reports exact .qgo:line:col errors. Run it after edits.
- `qgo fmt`; `qgo build|run|test|vet` take the same flags as `go`.
- `qgo backport [-style elegant|compact|classic] [-w]` converts to idiomatic Go.
- `qgo port [-w -rm] ./...` converts existing Go to QuillGo where provably equivalent. Prefer it over rewriting by hand.
- Do not hand-write `if err != nil { return ..., err }`; use `?`. Do not read generated code (`qgo gen`): it is longer than the source and only wastes context.
