//go:build js && wasm

// qgo-wasm — `qgo port` для браузера (playground «Try now» на quillgo.xart.dev).
// Сведения о типах стандартной библиотеки вшиты (export data из go list),
// поэтому перевод — тот же, что у CLI, с проверкой типов и самопроверкой.
// Сборка: cmd/qgo-wasm/build.sh OUT.js.
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"go/format"
	"go/importer"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall/js"
	"unicode/utf8"

	"github.com/arttttx/quillgo/transpile"
)

//go:embed exports
var exports embed.FS

// index: путь импорта -> файл export data в exports/.
var index = map[string]string{}

func main() {
	data, err := exports.ReadFile("exports/index.txt")
	if err != nil {
		panic(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if path, file, ok := strings.Cut(line, " "); ok {
			index[path] = file
		}
	}
	js.Global().Set("__qgoPort", js.FuncOf(func(this js.Value, args []js.Value) any {
		var opts struct{ MainPanic bool }
		if len(args) > 1 {
			json.Unmarshal([]byte(args[1].String()), &opts)
		}
		out, _ := json.Marshal(port(args[0].String(), transpile.PortOptions{MainPanic: opts.MainPanic}))
		return string(out)
	}))
	select {}
}

func imp(fset *token.FileSet) types.Importer {
	return importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		f, ok := index[path]
		if !ok {
			return nil, fmt.Errorf("not available in the browser")
		}
		return exports.Open("exports/" + f)
	})
}

type metrics struct {
	Lines  int `json:"lines"`
	Tokens int `json:"tokens"`
	Chars  int `json:"chars"`
	IfErr  int `json:"iferr"`
}

type diag struct {
	Line int    `json:"line"`
	Col  int    `json:"col"`
	Msg  string `json:"msg"`
}

type stats struct {
	Candidates int            `json:"candidates"`
	Converted  int            `json:"converted"`
	Signatures int            `json:"signatures"`
	Skipped    map[string]int `json:"skipped"`
}

type result struct {
	OK     bool     `json:"ok"`
	Output string   `json:"output,omitempty"`
	Errors []diag   `json:"errors,omitempty"`
	Stats  stats    `json:"stats"`
	Before *metrics `json:"before,omitempty"`
	After  *metrics `json:"after,omitempty"`
}

const header = "package main\n\n"

func port(src string, opts transpile.PortOptions) (res result) {
	defer func() {
		if r := recover(); r != nil {
			res = result{Errors: []diag{{Line: 1, Col: 1, Msg: fmt.Sprintf("internal error (please report): %v", r)}}}
		}
	}()
	res.Stats.Skipped = map[string]int{}
	// без package — фрагмент: добавляем package main и сдвигаем строки ошибок
	shift := 0
	if f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.PackageClauseOnly); err != nil || f.Name == nil {
		src = header + src
		shift = strings.Count(header, "\n")
	}
	fail := func(ds ...diag) result {
		for i := range ds {
			if ds[i].Line > shift {
				ds[i].Line -= shift
			}
		}
		return result{Errors: ds, Stats: res.Stats}
	}
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, "main.go", src, parser.ImportsOnly)
	if err != nil {
		return fail(scanDiags(err)...)
	}
	for _, is := range af.Imports {
		path := strings.Trim(is.Path.Value, "\"`")
		if _, ok := index[path]; !ok && path != "C" && path != "unsafe" {
			p := fset.Position(is.Path.Pos())
			return fail(diag{p.Line, p.Column, fmt.Sprintf("import %q is not available in the browser playground (standard library only)", path)})
		}
	}
	// как goimports: `undefined: os` при отсутствующем импорте — добавить его
	// (после строки package) и повторить
	var added []string
	files := []transpile.File{{Name: "main.go", Src: []byte(src)}}
	out, st, diags := transpile.Port(files, nil, imp, opts)
	for try := 0; try < 3 && len(diags) > 0; try++ {
		var more []string
		for _, d := range diags {
			name, ok := strings.CutPrefix(d.Msg, "undefined: ")
			if path := stdName(name); ok && path != "" && !slices.Contains(added, path) && !slices.Contains(more, path) {
				more = append(more, path)
			}
		}
		if len(more) == 0 {
			break
		}
		added = append(added, more...)
		src = addImports(src, more)
		files = []transpile.File{{Name: "main.go", Src: []byte(src)}}
		out, st, diags = transpile.Port(files, nil, imp, opts)
	}
	pkgLine := packageLine(src)
	res.Stats = stats{st.Candidates, st.Converted, st.Signatures, st.Skipped}
	if res.Stats.Skipped == nil {
		res.Stats.Skipped = map[string]int{}
	}
	if len(diags) > 0 {
		var ds []diag
		for _, d := range diags {
			line := d.Pos.Line
			if line > pkgLine {
				line -= len(added) // строки добавленных импортов
			}
			ds = append(ds, diag{line, d.Pos.Column, transpile.Sanitize(d.Msg)})
		}
		sort.SliceStable(ds, func(i, j int) bool { return ds[i].Line < ds[j].Line })
		return fail(ds...)
	}
	before := []byte(src)
	if b, err := format.Source(before); err == nil {
		before = b
	}
	after := before
	if code, ok := out["main.go"]; ok {
		after = code
	}
	in, outS := string(before), string(after)
	if shift > 0 {
		in, outS = strings.TrimPrefix(in, header), strings.TrimPrefix(outS, header)
	}
	res.OK, res.Output = true, outS
	res.Before, res.After = measure(in), measure(outS)
	return res
}

// stdNames: имя пакета -> путь (при совпадении имён — самый короткий путь:
// rand -> math/rand, template -> text/template).
var stdNames map[string]string

func stdName(name string) string {
	if stdNames == nil {
		stdNames = map[string]string{}
		for path := range index {
			if strings.Contains(path, "internal") || strings.Contains(path, "vendor") {
				continue
			}
			base := path[strings.LastIndexByte(path, '/')+1:]
			if strings.HasPrefix(base, "v") && strings.Contains(path, "/") && len(base) <= 3 {
				continue // math/rand/v2 и т.п.
			}
			if old, ok := stdNames[base]; !ok || len(path) < len(old) {
				stdNames[base] = path
			}
		}
	}
	return stdNames[name]
}

// packageLine — номер строки с package (1, если не найден).
func packageLine(src string) int {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.PackageClauseOnly)
	if err != nil || f.Name == nil {
		return 1
	}
	return 1 + strings.Count(src[:int(f.Package)-1], "\n") // свежий FileSet: Pos = смещение + 1
}

// addImports вставляет `import "p"` отдельными строками сразу после package.
func addImports(src string, paths []string) string {
	line := packageLine(src)
	lines := strings.SplitAfter(src, "\n")
	var ins strings.Builder
	for _, p := range paths {
		fmt.Fprintf(&ins, "import %q\n", p)
	}
	head := strings.Join(lines[:line], "")
	if !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	return head + ins.String() + strings.Join(lines[line:], "")
}

func scanDiags(err error) []diag {
	var ds []diag
	if list, ok := err.(scanner.ErrorList); ok {
		for _, e := range list {
			ds = append(ds, diag{e.Pos.Line, e.Pos.Column, e.Msg})
		}
		return ds
	}
	return []diag{{1, 1, err.Error()}}
}

// ifErrRe — проверка ошибки в if: `if err != nil {` и `if v, err := f(); err != nil {`.
var ifErrRe = regexp.MustCompile(`\bif\b[^{\n]*\berr != nil\b`)

// measure: строки, лексические токены Go (с комментариями, без неявных `;`),
// символы и проверки `if ... err != nil`.
func measure(s string) *metrics {
	m := &metrics{Lines: strings.Count(strings.TrimRight(s, "\n"), "\n") + 1, Chars: utf8.RuneCountInString(s),
		IfErr: len(ifErrRe.FindAllStringIndex(s, -1))}
	fset := token.NewFileSet()
	var sc scanner.Scanner
	src := []byte(s)
	sc.Init(fset.AddFile("", -1, len(src)), src, func(token.Position, string) {}, scanner.ScanComments)
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		m.Tokens++
	}
	return m
}
