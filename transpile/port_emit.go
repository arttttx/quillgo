package transpile

import (
	"go/ast"
	"go/token"
	"go/types"
)

func (p *porter) matchLabels(x ast.Expr) []any {
	if be, ok := x.(*ast.BinaryExpr); ok && be.Op == token.LOR {
		return append(p.matchLabels(be.X), p.matchLabels(be.Y)...)
	}
	return []any{p.spanOf(x.(*ast.CallExpr).Args[1])}
}

// joinParts: части через ", ".
func joinParts(xs []any) []any {
	var out []any
	for k, x := range xs {
		if k > 0 {
			out = append(out, ", ")
		}
		out = append(out, x)
	}
	return out
}

// dropUnusedZeroVars удаляет `var zero T`, если все его упоминания ушли.
func (p *porter) dropUnusedZeroVars() {
	for obj := range p.zeroRefs {
		v := obj.(*types.Var)
		alive := false
		for id, o := range p.info.Uses {
			if o == obj && p.kept(p.off(id.Pos())) {
				alive = true
				break
			}
		}
		if alive {
			continue
		}
		if d := p.zeroVar(v); d != nil {
			p.add(pedit{a: p.lineStart(p.off(d.Pos())), b: p.lineEnd(p.off(d.End()))})
		}
	}
}

// ---------------------------------------------------------------- генерация

// sigParts — `? T` / `? (A, B)` / `?`; типы — диапазоны исходника (импорты в них учитываются).
func (p *porter) sigParts(results []ast.Expr) []any {
	switch len(results) {
	case 0:
		return []any{"?"}
	case 1:
		return []any{"? ", p.spanOf(results[0])}
	}
	parts := []any{"? ("}
	for k, r := range results {
		if k > 0 {
			parts = append(parts, ", ")
		}
		parts = append(parts, p.spanOf(r))
	}
	return append(parts, ")")
}

func (p *porter) convertSignature(fc *funcCtx) {
	a := p.off(fc.typ.Params.Closing) + 1
	b := p.off(fc.typ.Results.End())
	p.add(pedit{a: a, b: b, parts: p.sigParts(fc.results)})
	n := len(fc.results)
	p.eachReturn(fc, func(r *ast.ReturnStmt) {
		if len(r.Results) != n+1 || !p.isNil(r.Results[n]) {
			return
		}
		if n == 0 {
			// `return nil` в конце тела не нужен, в середине — голый return
			if len(fc.body.List) > 0 && fc.body.List[len(fc.body.List)-1] == r {
				p.add(pedit{a: p.lineStart(p.off(r.Pos())), b: p.lineEnd(p.off(r.End()))})
				return
			}
			p.add(pedit{a: p.off(r.Results[0].Pos()) - 1, b: p.off(r.End())})
			return
		}
		a, b := p.off(r.Results[n-1].End()), p.off(r.Results[n].End())
		if p.hasComment(a, b) {
			return // `return x /*c*/, nil` — полный набор значений тоже валиден
		}
		p.add(pedit{a: a, b: b})
	})
}

// convertFuncTypes: типы функций и методы интерфейсов (T, error) -> ? T.
func (p *porter) convertFuncTypes(fns []*funcCtx) {
	own := map[*ast.FuncType]bool{}
	for _, fc := range fns {
		own[fc.typ] = true
	}
	ast.Inspect(p.file, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncDecl:
			if v.Type != nil {
				own[v.Type] = true // сигнатуры функций решаются по телу
			}
		case *ast.FuncLit:
			own[v.Type] = true
		case *ast.FuncType:
			if own[v] || v.Results == nil || len(v.Results.List) < 2 {
				return true
			}
			var rs []ast.Expr
			for _, f := range v.Results.List {
				if len(f.Names) > 0 {
					return true
				}
				rs = append(rs, f.Type)
			}
			if tv, ok := p.info.Types[rs[len(rs)-1]]; !ok || !types.Identical(tv.Type, errorType) {
				return true
			}
			a := p.off(v.Params.Closing) + 1
			p.add(pedit{a: a, b: p.off(v.Results.End()), parts: p.sigParts(rs[:len(rs)-1])})
		}
		return true
	})
}

func (p *porter) emitSite(s *site) {
	suffix := []any{"?"}
	switch s.kind {
	case kindMsg:
		suffix = []any{"? " + s.handler}
	case kindWrap:
		suffix = []any{"? ", p.spanOf(s.handlerX)}
	}
	if n := len(s.orVals); n > 0 {
		suffix = append(suffix, " or ", span{p.off(s.orVals[0].Pos()), p.off(s.orVals[n-1].End())})
	}
	var rhs span
	var head []any // LHS и оператор
	if s.assign != nil {
		rhs = p.spanOf(s.assign.Rhs[0])
		lhs := s.assign.Lhs[:len(s.assign.Lhs)-1]
		if !p.allBlank(lhs) {
			op := " = "
			if s.assign.Tok == token.DEFINE {
				for _, x := range lhs {
					if id, ok := x.(*ast.Ident); ok && id.Name != "_" && p.info.Defs[id] != nil {
						op = " := "
						break
					}
				}
			}
			head = append(head, span{p.off(lhs[0].Pos()), p.off(lhs[len(lhs)-1].End())}, op)
		}
	} else {
		as := s.ifs.Init.(*ast.AssignStmt)
		rhs = p.spanOf(as.Rhs[0])
	}
	start := s.ifs.Pos()
	if s.assign != nil {
		start = s.assign.Pos()
	}
	// `?` — постфикс с высшим приоритетом: для <-ch, *p, a+b нужны скобки
	var rhsExpr ast.Expr
	if s.assign != nil {
		rhsExpr = s.assign.Rhs[0]
	} else {
		rhsExpr = s.ifs.Init.(*ast.AssignStmt).Rhs[0]
	}
	var rhsParts []any
	switch rhsExpr.(type) {
	case *ast.UnaryExpr, *ast.BinaryExpr, *ast.StarExpr:
		rhsParts = []any{"(", rhs, ")"}
	default:
		rhsParts = []any{rhs}
	}
	parts := append(append(head, rhsParts...), suffix...)
	if s.trailing != "" && s.kind != kindMatchIf && s.kind != kindMatchSwitch {
		parts = append(parts, " "+s.trailing)
	}
	switch s.kind {
	case kindMatchIf:
		parts = append(parts, " {"+trailingSuffix(s.trailing)+"\n")
		for _, st := range s.matchSt {
			ifs := st.(*ast.IfStmt)
			parts = append(parts, joinParts(p.matchLabels(ifs.Cond))...)
			parts = append(parts, ":\n")
			list := ifs.Body.List
			parts = append(parts, span{p.off(list[0].Pos()), p.off(list[len(list)-1].End())}, "\n")
		}
		parts = append(parts, "}")
	case kindMatchSwitch:
		parts = append(parts, " {"+trailingSuffix(s.trailing)+"\n")
		sw := s.matchSt[0].(*ast.SwitchStmt)
		for _, c := range sw.Body.List {
			cc := c.(*ast.CaseClause)
			if cc.List == nil {
				parts = append(parts, "default:\n")
			} else {
				var labels []any
				for _, x := range cc.List {
					labels = append(labels, p.matchLabels(x)...)
				}
				parts = append(parts, joinParts(labels)...)
				parts = append(parts, ":\n")
			}
			if len(cc.Body) > 0 {
				parts = append(parts, span{p.off(cc.Body[0].Pos()), p.off(cc.Body[len(cc.Body)-1].End())}, "\n")
			}
		}
		parts = append(parts, "}")
	}
	p.add(pedit{a: p.off(start), b: p.off(s.ifs.End()), parts: parts})
}

func trailingSuffix(c string) string {
	if c == "" {
		return ""
	}
	return " " + c
}

// dropUnusedImports удаляет импорты, все упоминания которых ушли вместе с переводом.
func (p *porter) dropUnusedImports() {
	uses := map[*types.PkgName][]int{}
	for id, obj := range p.info.Uses {
		if pn, ok := obj.(*types.PkgName); ok && p.fset.File(id.Pos()) == p.fset.File(p.file.Pos()) {
			uses[pn] = append(uses[pn], p.off(id.Pos()))
		}
	}
	for _, gd := range p.file.Decls {
		g, ok := gd.(*ast.GenDecl)
		if !ok || g.Tok != token.IMPORT {
			continue
		}
		for _, spec := range g.Specs {
			is := spec.(*ast.ImportSpec)
			var pn *types.PkgName
			if is.Name != nil {
				pn, _ = p.info.Defs[is.Name].(*types.PkgName)
			} else {
				pn, _ = p.info.Implicits[is].(*types.PkgName)
			}
			if pn == nil || len(uses[pn]) == 0 || (is.Name != nil && (is.Name.Name == "_" || is.Name.Name == ".")) {
				continue
			}
			alive := false
			for _, off := range uses[pn] {
				if p.kept(off) {
					alive = true
					break
				}
			}
			if alive {
				continue
			}
			if g.Lparen.IsValid() && len(g.Specs) > 1 {
				p.add(pedit{a: p.lineStart(p.off(is.Pos())), b: p.lineEnd(p.off(is.End()))})
			} else {
				p.add(pedit{a: p.off(g.Pos()), b: p.lineEnd(p.off(g.End()))})
			}
		}
	}
}

// hasComment: в src[a:b] есть комментарий.
func (p *porter) hasComment(a, b int) bool {
	for _, cg := range p.file.Comments {
		if o := p.off(cg.Pos()); o >= a && o < b {
			return true
		}
	}
	return false
}

func (p *porter) lineStart(off int) int {
	for off > 0 && p.src[off-1] != '\n' {
		if p.src[off-1] != ' ' && p.src[off-1] != '\t' {
			return off
		}
		off--
	}
	return off
}

func (p *porter) lineEnd(off int) int {
	k := off
	for k < len(p.src) && (p.src[k] == ' ' || p.src[k] == '\t') {
		k++
	}
	if k < len(p.src) && p.src[k] == '\n' {
		return k + 1
	}
	return off
}
