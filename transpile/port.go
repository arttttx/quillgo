package transpile

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"sort"
	"strings"
)

// PortOptions настраивает перевод Go -> QuillGo.
type PortOptions struct {
	// MainPanic: в main/init переводить `if err != nil { log.Fatal(err) }` в `?`.
	// Это меняет поведение (panic вместо exit 1), поэтому только по явному флагу.
	// `panic(err)` переводится всегда: это ровно семантика main()?.
	MainPanic bool
}

// PortStats — что удалось перевести.
type PortStats struct {
	Candidates int            // найдено проверок `if err != nil`, похожих на проброс
	Converted  int            // переведено в `?`
	Signatures int            // функций стало ?-функциями
	Skipped    map[string]int // причина -> количество
	// ByFile — то же по каждому файлу (ключ — путь .go)
	ByFile map[string]PortStats
}

func (st *PortStats) skip(reason string, n int) {
	if st.Skipped == nil {
		st.Skipped = map[string]int{}
	}
	st.Skipped[reason] += n
}

// PortName — имя .qgo для .go файла.
func PortName(goPath string) string { return strings.TrimSuffix(goPath, ".go") + ".qgo" }

// Port переводит обычные Go файлы пакета в QuillGo. Переводится только то,
// эквивалентность чего доказана по типам; остальное остаётся обычным Go
// (QuillGo — надмножество Go). Результат проверяется компилятором QuillGo.
//
//	goFiles  — файлы для перевода (обычный Go);
//	qgoFiles — уже существующие .qgo файлы пакета (для проверки типов).
//
// Возвращает новые .qgo (ключ — путь исходного .go); файлы без изменений не возвращаются.
func Port(goFiles, qgoFiles []File, imp ImporterFunc, opts PortOptions) (map[string][]byte, PortStats, Diagnostics) {
	var stats PortStats
	var gen map[string][]byte
	if len(qgoFiles) > 0 {
		res := Package(qgoFiles, goFiles, imp)
		if len(res.Diags) > 0 {
			return nil, stats, res.Diags
		}
		gen = res.Generated
	}
	fset := token.NewFileSet()
	var files []*ast.File
	goAST := map[string]*ast.File{}
	var diags Diagnostics
	for _, f := range goFiles {
		af, err := parser.ParseFile(fset, f.Name, f.Src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			diags = append(diags, toDiags(f.Name, err)...)
			continue
		}
		files = append(files, af)
		goAST[f.Name] = af
	}
	for name, code := range gen {
		af, err := parser.ParseFile(fset, name+".go", code, parser.SkipObjectResolution)
		if err == nil {
			files = append(files, af)
		}
	}
	if len(diags) > 0 || len(files) == 0 {
		return nil, stats, diags
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{}, Implicits: map[ast.Node]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	var terrs Diagnostics
	conf := types.Config{Importer: imp(fset), FakeImportC: true, Error: func(err error) {
		if te, ok := err.(types.Error); ok && !te.Soft {
			terrs = append(terrs, Diagnostic{Pos: te.Fset.Position(te.Pos), Msg: te.Msg})
		}
	}}
	conf.Check(files[0].Name.Name, fset, files, info)
	if len(terrs) > 0 {
		sortDiags(terrs)
		return nil, stats, terrs
	}

	out := map[string][]byte{}
	for _, f := range goFiles {
		af := goAST[f.Name]
		if af == nil || skipPortFile(af, f.Src) {
			continue
		}
		var fst PortStats
		p := &porter{fset: fset, file: af, src: f.Src, info: info, opts: opts, stats: &fst}
		code, changed := p.port()
		stats.Candidates += fst.Candidates
		stats.Converted += fst.Converted
		stats.Signatures += fst.Signatures
		for k, v := range fst.Skipped {
			stats.skip(k, v)
		}
		if stats.ByFile == nil {
			stats.ByFile = map[string]PortStats{}
		}
		stats.ByFile[f.Name] = fst
		if !changed {
			continue
		}
		formatted, err := Format(code)
		if err != nil {
			return nil, stats, Diagnostics{{Pos: token.Position{Filename: f.Name, Line: 1, Column: 1},
				Msg: "port produced code that does not format (please report): " + err.Error()}}
		}
		out[f.Name] = formatted
	}
	if len(out) == 0 {
		return out, stats, nil
	}

	// Проверка: новый пакет (старые .qgo + новые .qgo + оставшиеся .go) компилируется.
	var newQgo, rest []File
	newQgo = append(newQgo, qgoFiles...)
	for _, f := range goFiles {
		if code, ok := out[f.Name]; ok {
			newQgo = append(newQgo, File{Name: PortName(f.Name), Src: code})
		} else {
			rest = append(rest, f)
		}
	}
	if res := Package(newQgo, rest, imp); len(res.Diags) > 0 {
		for k := range res.Diags {
			res.Diags[k].Msg = "port produced invalid code (please report): " + res.Diags[k].Msg
		}
		return nil, stats, res.Diags
	}
	return out, stats, nil
}

// skipPortFile: сгенерированные, cgo и уже qgo-файлы не переводятся.
func skipPortFile(af *ast.File, src []byte) bool {
	if IsGenerated(src) || ast.IsGenerated(af) {
		return true
	}
	for _, im := range af.Imports {
		if im.Path.Value == `"C"` {
			return true
		}
	}
	for _, cg := range af.Comments {
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, "//go:build") && strings.Contains(c.Text, "qgo") {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------- правки

type span struct{ a, b int }

// pedit заменяет src[a:b] на последовательность частей: строк и исходных
// диапазонов (те рендерятся рекурсивно, с вложенными правками).
type pedit struct {
	a, b  int
	parts []any // string | span
}

type porter struct {
	fset     *token.FileSet
	file     *ast.File
	src      []byte
	info     *types.Info
	opts     PortOptions
	stats    *PortStats
	edits    []pedit
	zeroRefs map[types.Object]bool // var zero T, использованные как нулевые значения

	// индексы файла (buildIndex)
	defs      map[types.Object]*ast.Ident
	bareDecls map[*ast.Ident]*ast.DeclStmt
	mutated   map[types.Object]bool
}

func (p *porter) off(pos token.Pos) int  { return p.fset.Position(pos).Offset }
func (p *porter) spanOf(n ast.Node) span { return span{p.off(n.Pos()), p.off(n.End())} }

func (p *porter) add(e pedit) { p.edits = append(p.edits, e) }

// render выводит src[a:b] с применением правок, лежащих внутри.
func (p *porter) render(a, b int) string {
	var sb strings.Builder
	pos := a
	first := sort.Search(len(p.edits), func(i int) bool { return p.edits[i].a >= a })
	for _, e := range p.edits[first:] {
		if e.a >= b {
			break
		}
		if e.a < pos || e.b > b {
			continue // вложенная правка — выводится рекурсивно внутри объемлющей
		}
		sb.Write(p.src[pos:e.a])
		for _, part := range e.parts {
			switch v := part.(type) {
			case string:
				sb.WriteString(v)
			case span:
				sb.WriteString(p.render(v.a, v.b))
			}
		}
		pos = e.b
	}
	sb.Write(p.src[pos:b])
	return sb.String()
}

// kept: исходная позиция off остаётся в результате (не удалена правкой).
func (p *porter) kept(off int) bool {
	for _, e := range p.edits {
		if off < e.a || off >= e.b {
			continue
		}
		in := false
		for _, part := range e.parts {
			if s, ok := part.(span); ok && off >= s.a && off < s.b {
				in = true
				break
			}
		}
		if !in {
			return false
		}
	}
	return true
}

func (p *porter) sortEdits() {
	sort.SliceStable(p.edits, func(i, j int) bool {
		if p.edits[i].a != p.edits[j].a {
			return p.edits[i].a < p.edits[j].a
		}
		return p.edits[i].b > p.edits[j].b // объемлющая раньше
	})
}

// funcCtx — функция, в которой ищутся проверки.
type funcCtx struct {
	typ       *ast.FuncType
	body      *ast.BlockStmt
	results   []ast.Expr // типы результатов без error
	resTypes  []types.Type
	fallible  bool // (..., error) без имён
	panicMode bool // main/init без результатов
}

type siteKind int

const (
	kindPropagate siteKind = iota
	kindMsg
	kindWrap
	kindMatchIf
	kindMatchSwitch
)

type site struct {
	fn       *funcCtx
	obj      types.Object
	assign   *ast.AssignStmt // форма A (nil для формы B)
	ifs      *ast.IfStmt
	kind     siteKind
	handler  string   // kindMsg: сообщение в кавычках
	handlerX ast.Expr // kindWrap: выражение-sentinel
	owned    []*ast.Ident
	matchSt  []ast.Stmt // форма match: тело if err != nil
	finalRet *ast.ReturnStmt
	trailing string     // однострочный комментарий, переносимый в конец новой строки
	orVals   []ast.Expr // `? or v...`: ненулевые значения, возвращаемые с ошибкой
}

func (p *porter) port() ([]byte, bool) {
	var fns []*funcCtx
	ast.Inspect(p.file, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				if fc := p.funcCtx(d.Type, d.Body, d.Recv == nil && (d.Name.Name == "main" || d.Name.Name == "init")); fc != nil {
					fns = append(fns, fc)
				}
			}
		case *ast.FuncLit:
			if fc := p.funcCtx(d.Type, d.Body, false); fc != nil {
				fns = append(fns, fc)
			}
		}
		return true
	})

	refs := p.collectRefs()
	var sites []*site
	for _, fc := range fns {
		if p.delegates(fc) {
			// `return g()` с несколькими значениями нельзя выразить в ?-функции
			// (return добавит nil): функция остаётся обычной Go
			if n := len(p.findSites(fc)); n > 0 {
				p.stats.skip("function returns a multi-value call", n)
			}
			fc.fallible = false
			continue
		}
		sites = append(sites, p.findSites(fc)...)
	}
	p.stats.Candidates += len(sites)

	// Все упоминания переменной ошибки должны принадлежать переводимым местам.
	byObj := map[types.Object][]*site{}
	for _, s := range sites {
		byObj[s.obj] = append(byObj[s.obj], s)
	}
	converted := map[*funcCtx]int{}
	var good []*site
	declsToDrop := map[*ast.DeclStmt]bool{}
	for obj, ss := range byObj {
		owned := map[*ast.Ident]bool{}
		for _, s := range ss {
			for _, id := range s.owned {
				owned[id] = true
			}
		}
		ok := true
		var dropDecl *ast.DeclStmt
		for _, id := range refs[obj] {
			if owned[id] {
				continue
			}
			if d := p.bareVarDecl(id); d != nil && dropDecl == nil {
				dropDecl = d // `var err error` без значения — удалим вместе с проверками
				continue
			}
			ok = false
			break
		}
		if !ok {
			p.stats.skip("error variable is used elsewhere", len(ss))
			continue
		}
		if dropDecl != nil {
			declsToDrop[dropDecl] = true
		}
		for _, s := range ss {
			good = append(good, s)
			converted[s.fn]++
		}
	}

	// сигнатуры и return
	for _, fc := range fns {
		switch {
		case fc.panicMode:
			if converted[fc] > 0 {
				a := p.off(fc.typ.Params.Closing) + 1
				p.add(pedit{a: a, b: a, parts: []any{"?"}})
				p.stats.Signatures++
			}
		case fc.fallible:
			hasNilRet := false
			if len(fc.results) > 0 {
				p.eachReturn(fc, func(r *ast.ReturnStmt) {
					if len(r.Results) == len(fc.results)+1 && p.isNil(r.Results[len(r.Results)-1]) {
						hasNilRet = true
					}
				})
			}
			if converted[fc] == 0 && !hasNilRet {
				continue
			}
			p.convertSignature(fc)
			p.stats.Signatures++
		}
	}
	for _, s := range good {
		p.emitSite(s)
	}
	p.stats.Converted += len(good)
	for d := range declsToDrop {
		p.add(pedit{a: p.lineStart(p.off(d.Pos())), b: p.lineEnd(p.off(d.End()))})
	}
	p.convertFuncTypes(fns)

	if len(p.edits) == 0 {
		return nil, false
	}
	p.sortEdits()
	p.dropUnusedZeroVars()
	p.sortEdits()
	p.dropUnusedImports()
	p.sortEdits()
	return []byte(p.render(0, len(p.src))), true
}
