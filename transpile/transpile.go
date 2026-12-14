// Package transpile переводит QuillGo-синтаксис (оператор `?`) в обычный Go.
//
// Сигнатуры:
//
//	func f(...)? T { ... }        ->  func f(...) (T, error) { ... }
//	func f(...)? (A, B) { ... }   ->  func f(...) (A, B, error) { ... }
//	func f(...)? { ... }          ->  func f(...) error { ... }
//	func(...)? T                  ->  func(...) (T, error)        (тип)
//	interface{ M()? T }           ->  interface{ M() (T, error) }
//	func main()? / func init()?   ->  сигнатура не меняется, ошибка -> panic(err)
//
// Внутри ?-функции:
//
//	return x              -> return x, nil
//	return x, err         -> как есть (полный набор значений)
//	v := call()?          -> v, e := call(); if e != nil { return <zero...>, e }
//	v = call()?           -> var e error; v, e = call(); if e != nil { ... }
//	var v T = call()?     -> var v T; var e error; v, e = call(); if e != nil { ... }
//	call()?               -> if _, ..., e := call(); e != nil { ... }
//	return call()?        -> t, e := call(); if e != nil { ... }; return t, nil
//	g(a(), call()?)       -> t1 := a(); v, e := call(); if e != nil { ... }; g(t1, v)
//
// Обработчики после `?`:
//
//	call()? "context"     -> fmt.Errorf("%s: %w", "context", e)
//	call()? ErrX          -> fmt.Errorf("%w: %w", ErrX, e)
//	call()? { ErrX: ...; default: ... }   -> switch { case errors.Is(err, ErrX): ... }
//
// Нулевые значения выводятся из текста типа результата: 0, "", false, nil,
// а в общем случае *new(T), что корректно для любого типа, включая параметры дженериков.
//
// Позиции. Каждая строка исходника остаётся на своей строке. Директивы
// //line и /*line file:L:C*/ отображают каждый пользовательский токен на его
// исходную строку и колонку, поэтому ошибки компилятора, паники и отладчик
// указывают в .qgo. Синтетический код привязывается к позиции `?`.
//
// Количество значений, которое возвращает операнд `?`, без типов неизвестно.
// Пакетный проход (Package) узнаёт его из go/types и передаёт через Options.Sites.
package transpile

import (
	"bytes"
	"fmt"
	"go/format"
	"go/parser"
	"go/scanner"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// Options настраивает транспиляцию.
// FuncInfo — сведения о ?-функции, известные после проверки типов.
type FuncInfo struct {
	// Zeros — виды нулевых значений результатов: "0", `""`, "false", "nil",
	// "{}" (T{}), "var" (параметр типа).
	Zeros []string
	// Terminating: тело кончается терминирующим оператором (`for {}` без break,
	// switch, все ветки которого возвращают, panic) — неявный return не нужен.
	Terminating bool
}

type Options struct {
	// Filename используется в сообщениях об ошибках и в директивах //line.
	Filename string
	// LineDirective включает директивы позиций (//line, /*line*/).
	LineDirective bool
	// Pretty прогоняет результат через gofmt без директив: для чтения человеком.
	Pretty bool
	// Sites — сведения о типах операндов `?`, полученные из go/types (ключ — Site.ID).
	Sites map[int]SiteInfo
	// Funcs — сведения о ?-функциях из проверки типов (ключ — смещение `{`
	// тела в исходнике).
	Funcs map[int]FuncInfo
	// Backport — режим перевода в обычный Go для людей (идиоматичный стиль,
	// без директив и служебных имён). nil — режим компиляции.
	Backport *Style
}

// SiteInfo — то, что известно о конкретном `?` после проверки типов.
type SiteInfo struct {
	Values int    // количество значений операнда без завершающего error
	Err    string // если не пусто — диагностика для этого `?`
}

// Site — одно применение `?` в исходнике.
type Site struct {
	ID     int
	Off    int    // смещение `?` в исходнике
	OpText string // текст операнда (для сообщений)
}

// Result — результат транспиляции.
type Result struct {
	Code []byte
	// Changed == false, если в файле нет ни одной ?-конструкции
	// (тогда Code — исходник без изменений).
	Changed bool
	Sites   []Site
	// Soft — ошибки применения `?` (по данным о типах). Код при этом
	// сгенерирован, чтобы проверка типов могла найти остальные ошибки.
	Soft scanner.ErrorList
}

type tok struct {
	off, end int
	tok      token.Token
	text     string
}

type piece struct {
	gap, text string
	off       int  // смещение в исходнике (для синтетики — якорь)
	synth     bool // сгенерировано транспайлером
	comment   bool
	ret       bool // синтетический оператор, завершающийся return
	fn        int  // глубина вложенности функций при выводе (тела замыканий глубже)
}

type frame struct {
	openIdx     int             // piece с `{` тела
	used        map[string]bool // идентификаторы, занятые в функции
	errConflict bool            // пользователь сам объявляет err
	declared    map[string]bool // backport: имена, объявленные в функции (параметры, :=, var)
	zeroKinds   []string        // из Options.Funcs
	terminating bool            // из Options.Funcs
	zeroVars    [][2]string     // backport: var zero T (имя, тип)
	try         bool
	panicMode   bool     // main()?/init()?
	results     []string // типы результатов без error
	retDepth    int      // глубина незакрытого `return`, -1 если нет
	retIdx      int
	bodyDepth   int
	lastRet     bool
}

type braceKind int

const (
	kindBlock   braceKind = iota
	kindFunc              // тело функции
	kindLiteral           // composite literal
	kindType              // struct{...} / interface{...}
	kindMatch             // f()? { ErrX: ... }
)

type braceCtx struct {
	kind      braceKind
	prevStmt  int
	prevParen int
	match     *matchCtx
	decl      map[string]bool // backport: имена, объявленные транспайлером в блоке
}

type matchCtx struct {
	propagate  string
	hasDefault bool
	suffix     string
	anchor     int
	blankAfter bool
}

// Псевдонимы импортов, которые добавляет транспайлер. Они ставятся на строку
// package, чтобы не сдвигать строки, и не конфликтуют с импортами пользователя.
const (
	errorsPkg = "__qgoErrors"
	fmtPkg    = "__qgoFmt"
)

type state struct {
	opts    Options
	fset    *token.FileSet
	file    *token.File
	src     []byte
	toks    []tok
	out     []piece
	prevEnd int

	depth      int
	paren      int
	braces     []braceCtx
	frames     []*frame
	stmtStart  int
	caseColon  bool
	lastClosed braceKind
	counter    int
	changed    bool
	errs       scanner.ErrorList
	soft       scanner.ErrorList
	sites      []Site

	pkgIdx     int
	needErrors bool
	needFmt    bool
	needLog    bool

	zeroAliases [][2]string // имя -> тип (shadowedResult)

	bp        *Style            // backport
	aliases   map[string]string // backport: путь -> алиас (имя пакета перекрыто в функции)
	imported  map[string]string // путь -> имя (для backport: errors/fmt/log)
	importIdx int               // piece первого `import`
	importEnd int               // piece, закрывающий первое объявление импорта
	importGrp bool              // первое объявление импорта — с ( )
}

var bom = []byte("\xef\xbb\xbf")

// Source транспилирует один файл.
func Source(src []byte, opts Options) (*Result, error) {
	if opts.Filename == "" {
		opts.Filename = "input.qgo"
	}
	orig := src
	src = bytes.TrimPrefix(src, bom)
	if opts.Backport != nil {
		opts.LineDirective, opts.Pretty = false, true
	}
	s := &state{opts: opts, fset: token.NewFileSet(), src: src, pkgIdx: -1, bp: opts.Backport,
		imported: map[string]string{}, importIdx: -1, importEnd: -1}
	if err := s.scan(); err != nil {
		return nil, err
	}
	s.run()
	if len(s.errs) > 0 {
		s.errs.Sort()
		return nil, s.errs
	}
	if !s.changed {
		return &Result{Code: orig}, nil
	}

	if s.bp != nil {
		s.injectImports()
	} else if (s.needErrors || s.needFmt) && s.pkgIdx >= 0 {
		var imps []string
		if s.needErrors {
			imps = append(imps, errorsPkg+` "errors"`)
		}
		if s.needFmt {
			imps = append(imps, fmtPkg+` "fmt"`)
		}
		p := &s.out[s.pkgIdx]
		p.text += "; import (" + strings.Join(imps, "; ") + ")"
		p.synth = true
	}

	dirs := opts.LineDirective && !opts.Pretty
	var body strings.Builder
	needDir := false
	for _, p := range s.out {
		body.WriteString(p.gap)
		if dirs && needDir && !p.synth && !p.comment && p.text != "" {
			body.WriteString(s.dir(p.off))
			needDir = false
		}
		body.WriteString(p.text)
		if p.synth {
			needDir = true
		}
	}
	for _, a := range s.zeroAliases {
		if s.bp != nil {
			fmt.Fprintf(&body, "\n\n// %s is the zero value's type, named here because its own name is shadowed where it is needed.\ntype %s = %s\n", a[0], a[0], a[1])
		} else {
			fmt.Fprintf(&body, "\n\ntype %s = %s\n", a[0], a[1])
		}
	}
	code := []byte(body.String())

	if _, err := parser.ParseFile(token.NewFileSet(), opts.Filename, code, parser.AllErrors|parser.SkipObjectResolution); err != nil {
		// Сюда попадаем только из-за бага транспайлера. Позиции уже указывают в .qgo.
		return nil, fmt.Errorf("qgo: internal error: generated code does not parse (please report): %w", err)
	}
	if opts.Pretty {
		formatted, err := format.Source(code)
		if err != nil {
			return nil, err
		}
		code = formatted
	}

	if s.bp != nil {
		return &Result{Code: code, Changed: true, Sites: s.sites}, nil
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by qgo from %s. DO NOT EDIT.\n\n", baseName(opts.Filename))
	if dirs {
		fmt.Fprintf(&buf, "//line %s:1:1\n", s.absName())
	}
	buf.Write(code)
	return &Result{Code: buf.Bytes(), Changed: true, Sites: s.sites, Soft: s.soft}, nil
}

// injectImports (backport): добавляет обычные импорты errors/fmt/log,
// которых нет в файле. gofmt затем отсортирует их внутри блока.
func (s *state) injectImports() {
	var need []string
	for _, p := range []struct {
		path string
		on   bool
	}{{"errors", s.needErrors}, {"fmt", s.needFmt}, {"log", s.needLog}} {
		if _, aliased := s.aliases[p.path]; aliased {
			continue // импортируется под алиасом ниже
		}
		if _, ok := s.imported[p.path]; p.on && !ok {
			need = append(need, strconv.Quote(p.path))
		}
	}
	for _, path := range []string{"errors", "fmt", "log"} {
		if alias, ok := s.aliases[path]; ok {
			need = append(need, alias+" "+strconv.Quote(path))
		}
	}
	if len(need) == 0 {
		return
	}
	lines := strings.Join(need, "\n")
	switch {
	case s.importIdx >= 0 && s.importGrp:
		s.out[s.importIdx+1].text += "\n" + lines
	case s.importIdx >= 0:
		s.out[s.importIdx].text = "import (\n" + lines + "\n"
		s.out[s.importEnd].text += "\n)"
	case s.pkgIdx >= 0:
		s.out[s.pkgIdx].text += "\n\nimport (\n" + lines + "\n)"
	}
}

// absName — абсолютное имя для директив: относительные имена Go разрешает
// относительно каталога сгенерированного файла.
func (s *state) absName() string {
	if a, err := filepath.Abs(s.opts.Filename); err == nil {
		return a
	}
	return s.opts.Filename
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// dir возвращает директиву, ставящую следующий токен на позицию off исходника.
func (s *state) dir(off int) string {
	if !s.opts.LineDirective || s.opts.Pretty {
		return ""
	}
	p := s.file.Position(s.file.Pos(off))
	return fmt.Sprintf("/*line %s:%d:%d*/", s.absName(), p.Line, p.Column)
}
