package transpile

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------- анализ

var errorType = types.Universe.Lookup("error").Type()

// implementsError: тип — error или реализует его (например, *ValidationError).
// `?` в QuillGo принимает такие значения с той же семантикой (сравнение с nil).
func implementsError(t types.Type) bool {
	return types.Identical(t, errorType) || types.Implements(t, errorIface)
}

func (p *porter) funcCtx(ft *ast.FuncType, body *ast.BlockStmt, mainLike bool) *funcCtx {
	fc := &funcCtx{typ: ft, body: body}
	if ft.Results == nil || len(ft.Results.List) == 0 {
		if mainLike && len(ft.Params.List) == 0 {
			fc.panicMode = true
			return fc
		}
		return nil
	}
	var types_ []ast.Expr
	for _, f := range ft.Results.List {
		if len(f.Names) > 0 {
			return nil
		}
		types_ = append(types_, f.Type)
	}
	last := types_[len(types_)-1]
	if tv, ok := p.info.Types[last]; !ok || !types.Identical(tv.Type, errorType) {
		return nil
	}
	fc.fallible = true
	fc.results = types_[:len(types_)-1]
	for _, t := range fc.results {
		fc.resTypes = append(fc.resTypes, p.info.Types[t].Type)
	}
	return fc
}

// collectRefs: все идентификаторы, ссылающиеся на локальные переменные типа error.
func (p *porter) collectRefs() map[types.Object][]*ast.Ident {
	refs := map[types.Object][]*ast.Ident{}
	add := func(id *ast.Ident, obj types.Object) {
		if v, ok := obj.(*types.Var); ok && v.Type() != nil && implementsError(v.Type()) && !v.IsField() {
			if p.fset.File(id.Pos()) == p.fset.File(p.file.Pos()) {
				refs[obj] = append(refs[obj], id)
			}
		}
	}
	for id, obj := range p.info.Defs {
		if obj != nil {
			add(id, obj)
		}
	}
	for id, obj := range p.info.Uses {
		add(id, obj)
	}
	return refs
}

// bareVarDecl: id — имя в `var err error` (без значения, единственное в объявлении).
func (p *porter) bareVarDecl(id *ast.Ident) *ast.DeclStmt {
	p.buildIndex()
	return p.bareDecls[id]
}

// buildIndex один раз на файл собирает: определения объектов, объявления
// `var x T` без значения и множество изменяемых переменных.
func (p *porter) buildIndex() {
	if p.defs != nil {
		return
	}
	p.defs = map[types.Object]*ast.Ident{}
	p.bareDecls = map[*ast.Ident]*ast.DeclStmt{}
	p.mutated = map[types.Object]bool{}
	file := p.fset.File(p.file.Pos())
	for id, o := range p.info.Defs {
		if o != nil && p.fset.File(id.Pos()) == file {
			p.defs[o] = id
		}
	}
	// mark помечает изменённой корневую переменную выражения: присваивание
	// `x.f = v`, `x.a[i] = v`, `x.n++` или `&x.f` меняют (или позволяют
	// изменить) значение x, и `var x T` перестаёт быть нулём
	mark := func(x ast.Expr) {
		for {
			switch v := ast.Unparen(x).(type) {
			case *ast.SelectorExpr:
				x = v.X
				continue
			case *ast.IndexExpr:
				x = v.X
				continue
			case *ast.IndexListExpr:
				x = v.X
				continue
			case *ast.SliceExpr:
				x = v.X
				continue
			case *ast.StarExpr:
				x = v.X
				continue
			case *ast.Ident:
				if o := p.info.Uses[v]; o != nil {
					p.mutated[o] = true
				}
			}
			return
		}
	}
	ast.Inspect(p.file, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.DeclStmt:
			if gd, ok := v.Decl.(*ast.GenDecl); ok && gd.Tok == token.VAR && len(gd.Specs) == 1 {
				if vs := gd.Specs[0].(*ast.ValueSpec); len(vs.Names) == 1 && len(vs.Values) == 0 {
					p.bareDecls[vs.Names[0]] = v
				}
			}
		case *ast.AssignStmt:
			for _, l := range v.Lhs {
				mark(l)
			}
		case *ast.IncDecStmt:
			mark(v.X)
		case *ast.UnaryExpr:
			if v.Op == token.AND {
				mark(v.X)
			}
		case *ast.RangeStmt:
			if v.Key != nil {
				mark(v.Key)
			}
			if v.Value != nil {
				mark(v.Value)
			}
		case *ast.SelectorExpr: // метод может изменить значение (указательный получатель)
			if sel, ok := p.info.Selections[v]; ok && sel.Kind() == types.MethodVal {
				mark(v.X)
			}
		}
		return true
	})
}

// stmtLists обходит списки операторов функции (не заходя во вложенные функции).
func stmtLists(body *ast.BlockStmt, fn func([]ast.Stmt)) {
	walk := func(n ast.Node) {
		ast.Inspect(n, func(m ast.Node) bool {
			switch v := m.(type) {
			case *ast.FuncLit:
				return false
			case *ast.BlockStmt:
				fn(v.List)
			case *ast.CaseClause:
				fn(v.Body)
			case *ast.CommClause:
				fn(v.Body)
			}
			return true
		})
	}
	walk(body)
}

func (p *porter) findSites(fc *funcCtx) []*site {
	var out []*site
	stmtLists(fc.body, func(list []ast.Stmt) {
		for i, st := range list {
			// форма B: if err := f(); err != nil { ... }
			if ifs, ok := st.(*ast.IfStmt); ok && ifs.Init != nil {
				as, ok := ifs.Init.(*ast.AssignStmt)
				if !ok || as.Tok != token.DEFINE || len(as.Rhs) != 1 {
					continue
				}
				e, obj := p.errIdent(as.Lhs[len(as.Lhs)-1])
				if e == nil || !p.allBlank(as.Lhs[:len(as.Lhs)-1]) {
					continue
				}
				if s := p.classify(fc, obj, nil, ifs); s != nil {
					s.owned = append(s.owned, e)
					out = append(out, s)
				}
				continue
			}
			// форма A: x, err := f() / x, err = f()  +  if err != nil { ... }
			as, ok := st.(*ast.AssignStmt)
			if !ok || len(as.Rhs) != 1 || (as.Tok != token.DEFINE && as.Tok != token.ASSIGN) || i+1 >= len(list) {
				continue
			}
			e, obj := p.errIdent(as.Lhs[len(as.Lhs)-1])
			if e == nil {
				continue
			}
			ifs, ok := list[i+1].(*ast.IfStmt)
			if !ok || ifs.Init != nil {
				continue
			}
			if s := p.classify(fc, obj, as, ifs); s != nil {
				s.owned = append(s.owned, e)
				out = append(out, s)
			}
		}
	})
	return out
}

func (p *porter) errIdent(x ast.Expr) (*ast.Ident, types.Object) {
	id, ok := x.(*ast.Ident)
	if !ok || id.Name == "_" {
		return nil, nil
	}
	obj := p.info.Defs[id]
	if obj == nil {
		obj = p.info.Uses[id]
	}
	v, ok := obj.(*types.Var)
	if !ok || !implementsError(v.Type()) || v.Parent() == nil || v.Parent() == v.Pkg().Scope() {
		return nil, nil
	}
	return id, obj
}

func (p *porter) allBlank(xs []ast.Expr) bool {
	for _, x := range xs {
		if id, ok := x.(*ast.Ident); !ok || id.Name != "_" {
			return false
		}
	}
	return true
}

func (p *porter) isObj(x ast.Expr, obj types.Object) (*ast.Ident, bool) {
	id, ok := x.(*ast.Ident)
	if !ok {
		return nil, false
	}
	return id, p.info.Uses[id] == obj
}

func (p *porter) isNil(x ast.Expr) bool {
	tv, ok := p.info.Types[x]
	return ok && tv.IsNil()
}

// classify разбирает `if err != nil { ... }` и решает, можно ли перевести.
func (p *porter) classify(fc *funcCtx, obj types.Object, as *ast.AssignStmt, ifs *ast.IfStmt) *site {
	if ifs.Else != nil {
		return nil
	}
	be, ok := ifs.Cond.(*ast.BinaryExpr)
	if !ok || be.Op != token.NEQ || !p.isNil(be.Y) {
		return nil
	}
	condID, ok := p.isObj(be.X, obj)
	if !ok {
		return nil
	}
	s := &site{fn: fc, obj: obj, assign: as, ifs: ifs, owned: []*ast.Ident{condID}}
	body := ifs.Body.List
	var res *site
	switch {
	case fc.panicMode:
		res = p.classifyPanic(s, body)
	case len(body) == 1:
		if r, ok := body[0].(*ast.ReturnStmt); ok {
			res = p.classifyReturn(s, r)
			break
		}
		res = p.classifyMatch(s, body)
	default:
		res = p.classifyMatch(s, body)
	}
	if res != nil && !p.checkComments(res) {
		p.stats.skip("comments inside the check", 1)
		return nil
	}
	return res
}

// classifyPanic (main/init): `panic(err)` и `panic(fmt.Errorf(...))` — ровно
// семантика main()?; log.Fatal — только с -main=panic.
func (p *porter) classifyPanic(s *site, body []ast.Stmt) *site {
	if len(body) != 1 {
		return nil
	}
	es, ok := body[0].(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := es.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return nil
	}
	switch {
	case isBuiltin(p.info, call.Fun, "panic"):
	case p.isPkgFunc(call.Fun, "log", "Fatal") && p.opts.MainPanic:
	default:
		if p.isPkgFunc(call.Fun, "log", "Fatal") {
			p.stats.skip("log.Fatal in main (use -main=panic)", 1)
		}
		return nil
	}
	if !p.errExpr(s, call.Args[0]) {
		return nil
	}
	return s
}

// checkComments: комментарии из удаляемой части проверки потерялись бы.
// Допустимы комментарии внутри сохраняемых фрагментов (выражение, тела веток
// match-блока) и однострочный комментарий в конце строки `if ... {` —
// он переносится в конец новой строки.
func (p *porter) checkComments(s *site) bool {
	start := s.ifs.Pos()
	if s.assign != nil {
		start = s.assign.Pos()
	}
	keep := p.keptSpans(s)
	openLine := p.fset.Position(s.ifs.Body.Lbrace).Line
	for _, cg := range p.file.Comments {
		if cg.Pos() < start || cg.Pos() >= s.ifs.End() {
			continue
		}
		for _, c := range cg.List {
			off := p.off(c.Pos())
			inside := false
			for _, k := range keep {
				if off >= k.a && off < k.b {
					inside = true
					break
				}
			}
			if inside {
				continue
			}
			line := p.fset.Position(c.Pos()).Line
			onOpen := c.Pos() > s.ifs.Body.Lbrace && line == openLine
			onAssign := s.assign != nil && c.Pos() >= s.assign.End() && line == p.fset.Position(s.assign.End()).Line
			if (onOpen || onAssign) && strings.HasPrefix(c.Text, "//") && s.trailing == "" {
				s.trailing = c.Text // переносится в конец новой строки
				continue
			}
			return false
		}
	}
	return true
}

// keptSpans — фрагменты исходника, которые переносятся в результат дословно.
func (p *porter) keptSpans(s *site) []span {
	var out []span
	if s.assign != nil {
		out = append(out, p.spanOf(s.assign.Rhs[0]))
		if lhs := s.assign.Lhs; len(lhs) > 1 {
			out = append(out, span{p.off(lhs[0].Pos()), p.off(lhs[len(lhs)-2].End())})
		}
	} else if as, ok := s.ifs.Init.(*ast.AssignStmt); ok {
		out = append(out, p.spanOf(as.Rhs[0]))
	}
	if n := len(s.orVals); n > 0 {
		out = append(out, span{p.off(s.orVals[0].Pos()), p.off(s.orVals[n-1].End())})
	}
	for _, st := range s.matchSt {
		switch v := st.(type) {
		case *ast.IfStmt:
			if l := v.Body.List; len(l) > 0 {
				out = append(out, span{p.off(l[0].Pos()), p.off(v.Body.Rbrace)})
			}
		case *ast.SwitchStmt:
			for _, c := range v.Body.List {
				cc := c.(*ast.CaseClause)
				if len(cc.Body) > 0 {
					out = append(out, span{p.off(cc.Colon) + 1, p.off(cc.Body[len(cc.Body)-1].End())})
				}
			}
		}
	}
	return out
}

// classifyReturn: `return <нули>, err` / обёртки.
func (p *porter) classifyReturn(s *site, r *ast.ReturnStmt) *site {
	fc := s.fn
	if len(r.Results) != len(fc.results)+1 {
		return nil
	}
	saved := maps.Clone(p.zeroRefs)
	allZero := true
	for k, x := range r.Results[:len(fc.results)] {
		if !p.isZero(x, fc.resTypes[k]) {
			allZero = false
		}
	}
	if !allZero {
		// `return -1, err` -> `? or -1`: значения вычисляются только при ошибке,
		// как и в исходнике; нельзя лишь ссылаться на err и на переменные,
		// которые объявляет сама проверяемая операция.
		p.zeroRefs = saved
		vals := r.Results[:len(fc.results)]
		if !p.orAllowed(s, vals) {
			p.stats.skip("non-zero values returned with the error", 1)
			return nil
		}
		s.orVals = vals
	}
	if !p.errExpr(s, r.Results[len(r.Results)-1]) {
		return nil
	}
	return s
}

// orAllowed: значения можно перенести в `? or ...`.
func (p *porter) orAllowed(s *site, vals []ast.Expr) bool {
	banned := map[types.Object]bool{s.obj: true}
	var as *ast.AssignStmt
	if s.assign != nil {
		as = s.assign
	} else if a, ok := s.ifs.Init.(*ast.AssignStmt); ok {
		as = a
	}
	if as != nil {
		for _, x := range as.Lhs {
			if id, ok := x.(*ast.Ident); ok {
				if o := p.info.Defs[id]; o != nil {
					banned[o] = true
				}
				if o := p.info.Uses[id]; o != nil {
					banned[o] = true // x, err = f(): `? or x` вернул бы уже изменённый x
				}
			}
		}
	}
	ok := true
	for _, v := range vals {
		ast.Inspect(v, func(n ast.Node) bool {
			if id, isID := n.(*ast.Ident); isID && banned[p.info.Uses[id]] {
				ok = false
			}
			return ok
		})
	}
	return ok
}

// errExpr разбирает выражение ошибки: err, fmt.Errorf("msg: %w", err),
// fmt.Errorf("%w: %w", ErrX, err). Заполняет вид и обработчик места.
func (p *porter) errExpr(s *site, last ast.Expr) bool {
	if id, ok := p.isObj(last, s.obj); ok {
		s.owned = append(s.owned, id)
		s.kind = kindPropagate
		return true
	}
	call, ok := last.(*ast.CallExpr)
	if !ok || !p.isPkgFunc(call.Fun, "fmt", "Errorf") || call.Ellipsis.IsValid() {
		p.stats.skip("custom error expression", 1)
		return false
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	format, err := strconv.Unquote(lit.Value)
	if err != nil {
		return false
	}
	switch len(call.Args) {
	case 2: // fmt.Errorf("msg: %w", err)
		id, ok := p.isObj(call.Args[1], s.obj)
		msg, cut := strings.CutSuffix(format, ": %w")
		if !ok || !cut || strings.Contains(msg, "%") {
			p.stats.skip("fmt.Errorf with a custom format", 1)
			return false
		}
		s.owned = append(s.owned, id)
		s.kind, s.handler = kindMsg, strconv.Quote(msg)
		return true
	case 3: // fmt.Errorf("%w: %w", ErrX, err)
		id, ok := p.isObj(call.Args[2], s.obj)
		if !ok || format != "%w: %w" || !p.handlerExpr(call.Args[1]) {
			p.stats.skip("fmt.Errorf with a custom format", 1)
			return false
		}
		if tv, ok := p.info.Types[call.Args[1]]; !ok || !types.AssignableTo(tv.Type, errorType) {
			return false
		}
		s.owned = append(s.owned, id)
		s.kind, s.handlerX = kindWrap, call.Args[1]
		return true
	}
	p.stats.skip("fmt.Errorf with a custom format", 1)
	return false
}

// handlerExpr: выражение допустимо как обработчик `? X`: a, a.b, a.B(...).
func (p *porter) handlerExpr(x ast.Expr) bool {
	switch v := x.(type) {
	case *ast.Ident:
		return true
	case *ast.SelectorExpr:
		return p.handlerExpr(v.X)
	case *ast.CallExpr:
		return !v.Ellipsis.IsValid() && p.handlerExpr(v.Fun)
	}
	return false
}

// classifyMatch: цепочка `if errors.Is(err, X) { ... return }` + `return <нули>, err`
// или switch { case errors.Is(err, X): ... }.
func (p *porter) classifyMatch(s *site, body []ast.Stmt) *site {
	fc := s.fn
	if len(body) == 0 {
		return nil
	}
	if s.obj.Name() != "err" && p.refsIn(body, s.obj) > p.ownedMatchRefs(body, s.obj) {
		return nil // в теле match-блока ошибка доступна только как err
	}
	// последний оператор — проброс (или switch с default)
	if sw, ok := body[len(body)-1].(*ast.SwitchStmt); ok && len(body) == 1 && sw.Tag == nil && sw.Init == nil {
		hasDefault := false
		for _, c := range sw.Body.List {
			cc := c.(*ast.CaseClause)
			if cc.List == nil {
				hasDefault = true
				if !terminates(p.info, cc.Body) {
					return nil
				}
				continue
			}
			for _, x := range cc.List {
				if !p.isMatchCond(x, s.obj, &s.owned) {
					return nil
				}
			}
			if !terminates(p.info, cc.Body) {
				return nil
			}
		}
		if !hasDefault {
			return nil // без default управление ушло бы дальше — это не проброс
		}
		s.kind, s.matchSt = kindMatchSwitch, body
		s.owned = append(s.owned, p.matchBodyRefs(body, s.obj)...)
		return s
	}
	r, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok || len(r.Results) != len(fc.results)+1 {
		return nil
	}
	for k, x := range r.Results[:len(fc.results)] {
		if !p.isZero(x, fc.resTypes[k]) {
			return nil
		}
	}
	lastID, ok := p.isObj(r.Results[len(r.Results)-1], s.obj)
	if !ok {
		return nil
	}
	if len(body) < 2 {
		return nil
	}
	for _, st := range body[:len(body)-1] {
		ifs, ok := st.(*ast.IfStmt)
		if !ok || ifs.Init != nil || ifs.Else != nil || !p.isMatchCond(ifs.Cond, s.obj, &s.owned) || !terminates(p.info, ifs.Body.List) {
			return nil
		}
	}
	s.owned = append(s.owned, lastID)
	s.owned = append(s.owned, p.matchBodyRefs(body[:len(body)-1], s.obj)...)
	s.kind, s.matchSt, s.finalRet = kindMatchIf, body[:len(body)-1], r
	return s
}

// isMatchCond: errors.Is(err, X) [|| errors.Is(err, Y) ...].
func (p *porter) isMatchCond(x ast.Expr, obj types.Object, owned *[]*ast.Ident) bool {
	if be, ok := x.(*ast.BinaryExpr); ok && be.Op == token.LOR {
		return p.isMatchCond(be.X, obj, owned) && p.isMatchCond(be.Y, obj, owned)
	}
	call, ok := x.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 || !p.isPkgFunc(call.Fun, "errors", "Is") {
		return false
	}
	id, ok := p.isObj(call.Args[0], obj)
	if !ok {
		return false
	}
	*owned = append(*owned, id)
	return true
}

// matchBodyRefs: упоминания err в телах веток (в match-блоке err — пойманная ошибка).
func (p *porter) matchBodyRefs(stmts []ast.Stmt, obj types.Object) []*ast.Ident {
	if obj.Name() != "err" {
		return nil
	}
	var ids []*ast.Ident
	for _, st := range stmts {
		ast.Inspect(st, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && p.info.Uses[id] == obj {
				ids = append(ids, id)
			}
			return true
		})
	}
	return ids
}

func (p *porter) refsIn(stmts []ast.Stmt, obj types.Object) int {
	n := 0
	for _, st := range stmts {
		ast.Inspect(st, func(m ast.Node) bool {
			if id, ok := m.(*ast.Ident); ok && p.info.Uses[id] == obj {
				n++
			}
			return true
		})
	}
	return n
}

// ownedMatchRefs: упоминания в условиях errors.Is(err, ...) и в финальном return.
func (p *porter) ownedMatchRefs(stmts []ast.Stmt, obj types.Object) int {
	var owned []*ast.Ident
	for _, st := range stmts {
		switch v := st.(type) {
		case *ast.IfStmt:
			p.isMatchCond(v.Cond, obj, &owned)
		case *ast.SwitchStmt:
			for _, c := range v.Body.List {
				for _, x := range c.(*ast.CaseClause).List {
					p.isMatchCond(x, obj, &owned)
				}
			}
		case *ast.ReturnStmt:
			if len(v.Results) > 0 {
				if _, ok := p.isObj(v.Results[len(v.Results)-1], obj); ok {
					owned = append(owned, nil)
				}
			}
		}
	}
	return len(owned)
}

// terminates: тело ветки заканчивается return или panic.
func terminates(info *types.Info, list []ast.Stmt) bool {
	if len(list) == 0 {
		return false
	}
	switch v := list[len(list)-1].(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.ExprStmt:
		if call, ok := v.X.(*ast.CallExpr); ok {
			return isBuiltin(info, call.Fun, "panic")
		}
	}
	return false
}

func isBuiltin(info *types.Info, fun ast.Expr, name string) bool {
	id, ok := fun.(*ast.Ident)
	if !ok || id.Name != name {
		return false
	}
	_, ok = info.Uses[id].(*types.Builtin)
	return ok
}

// isPkgFunc: fun — pkgpath.name (с учётом алиаса импорта).
func (p *porter) isPkgFunc(fun ast.Expr, path, name string) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	pn, ok := p.info.Uses[id].(*types.PkgName)
	return ok && pn.Imported().Path() == path
}

// isZero: x — нулевое значение типа t.
func (p *porter) isZero(x ast.Expr, t types.Type) bool {
	tv, ok := p.info.Types[x]
	if !ok {
		return false
	}
	if tv.IsNil() {
		return true // nil допустим только для типов, чей нуль — nil
	}
	// В интерфейсный результат нулём является только nil: 0, "" или T{} дали бы
	// ненулевой интерфейс (any(0) != nil), а `?` вернёт nil.
	if _, iface := t.Underlying().(*types.Interface); iface {
		if id, ok := ast.Unparen(x).(*ast.Ident); ok {
			if obj, ok := p.info.Uses[id].(*types.Var); ok && types.Identical(obj.Type(), t) && p.zeroVar(obj) != nil {
				p.noteZeroVar(obj)
				return true
			}
		}
		return false
	}
	if tv.Value != nil {
		switch tv.Value.Kind() {
		case constant.Bool:
			return !constant.BoolVal(tv.Value)
		case constant.String:
			return constant.StringVal(tv.Value) == ""
		case constant.Int, constant.Float, constant.Complex:
			return constant.Sign(tv.Value) == 0
		}
		return false
	}
	switch v := ast.Unparen(x).(type) {
	case *ast.CompositeLit:
		// T{} — нуль только для структур и массивов: []T{} и map[K]V{} не nil
		switch tv.Type.Underlying().(type) {
		case *types.Struct, *types.Array:
			return len(v.Elts) == 0 && types.Identical(tv.Type, t)
		}
	case *ast.StarExpr: // *new(T)
		if call, ok := v.X.(*ast.CallExpr); ok && isBuiltin(p.info, call.Fun, "new") {
			return types.Identical(tv.Type, t)
		}
	case *ast.Ident: // var zero T; ... return zero, err
		if obj, ok := p.info.Uses[v].(*types.Var); ok && types.Identical(obj.Type(), t) && p.zeroVar(obj) != nil {
			p.noteZeroVar(obj)
			return true
		}
	}
	return false
}

func (p *porter) noteZeroVar(obj types.Object) {
	if p.zeroRefs == nil {
		p.zeroRefs = map[types.Object]bool{}
	}
	p.zeroRefs[obj] = true
}

// zeroVar: obj объявлена как `var x T` без значения и нигде не изменяется
// (нет присваиваний, ++/--, взятия адреса, range) — значит, всегда нулевая.
// Возвращает объявление.
func (p *porter) zeroVar(obj *types.Var) *ast.DeclStmt {
	p.buildIndex()
	id := p.defs[obj]
	if id == nil || p.mutated[obj] {
		return nil
	}
	return p.bareDecls[id]
}

// delegates: в функции есть `return g()`, где g возвращает все значения сразу.
func (p *porter) delegates(fc *funcCtx) bool {
	if !fc.fallible || len(fc.results) == 0 {
		return false
	}
	found := false
	p.eachReturn(fc, func(r *ast.ReturnStmt) {
		if len(r.Results) == 1 {
			found = true
		}
	})
	return found
}

func (p *porter) eachReturn(fc *funcCtx, fn func(*ast.ReturnStmt)) {
	ast.Inspect(fc.body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			fn(v)
		}
		return true
	})
}
