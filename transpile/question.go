package transpile

import (
	"fmt"
	"go/token"
	"sort"
	"strings"
)

// ---------------------------------------------------------------- оператор ?

type handler struct {
	kind string // "", "msg", "wrap", "match"
	text string // для "wrap" — уже с директивами позиции
	end  int    // первый токен после обработчика (для match — индекс `{`)

	// `? or v1, v2`: при ошибке вернуть эти значения вместо нулевых.
	or    string // значения (с директивами позиции); "" — нет
	orN   int    // число значений
	orOff int    // позиция `or`
	orErr string // ошибка разбора `or`
}

// parseHandler разбирает необязательный обработчик после `?` в позиции i:
// "msg", ErrX или { ... }, затем необязательное `or значения`.
func (s *state) parseHandler(i int, allowMatch bool) handler {
	h := s.parseHandlerBase(i, allowMatch)
	if h.kind != "match" && s.isOr(h.end) {
		s.parseOr(&h)
	}
	return h
}

// isOr: в позиции j контекстное слово `or`, за которым идёт выражение
// (а не конец оператора: тогда `or` — обычный идентификатор-сентинел).
func (s *state) isOr(j int) bool {
	if !s.is(j, token.IDENT) || s.toks[j].text != "or" {
		return false
	}
	k := j + 1
	if k >= len(s.toks) {
		return false
	}
	switch s.toks[k].tok {
	case token.SEMICOLON, token.RBRACE, token.RPAREN, token.RBRACK, token.COMMA, token.EOF, token.COLON, token.COMMENT:
		return false
	}
	return true
}

// parseOr разбирает `or v1, v2, ...` до конца оператора.
func (s *state) parseOr(h *handler) {
	j := h.end
	h.orOff = s.toks[j].off
	depth := 0
	k := j + 1
	start := k
loop:
	for ; k < len(s.toks); k++ {
		switch s.toks[k].tok {
		case token.LPAREN, token.LBRACK, token.LBRACE:
			depth++
		case token.RPAREN, token.RBRACK:
			depth--
		case token.RBRACE:
			if depth == 0 {
				break loop
			}
			depth--
		case token.SEMICOLON, token.EOF:
			if depth == 0 {
				break loop
			}
		case token.COMMENT:
			if depth == 0 && strings.HasPrefix(s.toks[k].text, "//") {
				break loop
			}
		case token.COMMA:
			if depth == 0 {
				h.orN++
			}
		case token.ILLEGAL:
			if s.toks[k].text == "?" {
				h.orErr = "? is not allowed in the values after or"
			}
		}
	}
	end := k
	for end > start && s.is(end-1, token.COMMENT) {
		end--
	}
	if end == start {
		h.orErr = "expected values after or"
	}
	h.orN++
	var parts []string
	a := start
	d := 0
	for b := start; b <= end; b++ {
		if b < end {
			switch s.toks[b].tok {
			case token.LPAREN, token.LBRACK, token.LBRACE:
				d++
			case token.RPAREN, token.RBRACK, token.RBRACE:
				d--
			}
			if !(s.toks[b].tok == token.COMMA && d == 0) {
				continue
			}
		}
		if a < b {
			parts = append(parts, s.dir(s.toks[a].off)+s.rangeText(a, b))
		}
		a = b + 1
	}
	h.or = strings.Join(parts, ", ")
	h.end = end
}

func (s *state) parseHandlerBase(i int, allowMatch bool) handler {
	j := i + 1
	for s.is(j, token.COMMENT) && !strings.HasPrefix(s.toks[j].text, "//") {
		j++
	}
	switch {
	case s.isOr(j):
		return handler{end: j}
	case s.is(j, token.STRING):
		return handler{kind: "msg", text: s.toks[j].text, end: j + 1}
	case s.is(j, token.LBRACE) && allowMatch:
		return handler{kind: "match", end: j}
	case s.is(j, token.IDENT):
		k := j + 1
		for {
			if s.is(k, token.PERIOD) && s.is(k+1, token.IDENT) {
				k += 2
				continue
			}
			if s.is(k, token.LPAREN) {
				k = s.matchGroup(k) + 1
				continue
			}
			break
		}
		return handler{kind: "wrap", text: s.dir(s.toks[j].off) + s.rangeText(j, k), end: k}
	}
	return handler{end: i + 1}
}

func (s *state) question(i int) int {
	id := s.counter
	s.counter++
	s.changed = true
	qoff := s.toks[i].off
	fail := func(format string, args ...any) int {
		s.errorAt(qoff, format, args...)
		s.skip(i)
		return i + 1
	}
	if s.isQ(i - 1) {
		return fail("unexpected ? after ?")
	}
	if b := s.curBrace(); b != nil && b.kind == kindType {
		return s.interfaceMethod(i)
	}
	f := s.top()
	if f == nil || !f.try {
		if f == nil {
			return fail("? used outside of a function")
		}
		return fail("? used in a function without ? in its signature (declare it as func ...()? T)")
	}
	stmt := s.out[s.stmtStart:]
	if len(stmt) == 0 {
		return fail("? must follow an expression")
	}
	head := stmt[0].text
	if f.retDepth >= 0 && f.retIdx > s.stmtStart && head != "return" {
		return fail("unexpected ? (statement must start a new line or follow ;)")
	}
	switch head {
	case "for", "range":
		return fail("? is not allowed in a for clause; move the call into a separate statement before the loop")
	case "const", "goto", "break", "continue", "fallthrough", "case", "default", "select", "type", "import", "package":
		return fail("? is not allowed here")
	}
	isHeader := head == "if" || head == "switch"
	inLit := !s.inStmtCtx()

	h := s.parseHandler(i, !isHeader && !inLit)
	if h.or != "" || h.orErr != "" {
		switch {
		case h.orErr != "":
			return fail("%s", h.orErr)
		case f.panicMode:
			return fail("? or is not allowed in main()? or init()?: an error there panics, so there is nothing to return")
		case len(f.results) == 0:
			return fail("? or needs a function that returns values besides the error")
		case h.orN != len(f.results):
			return fail("? or gives %s, but the function returns %s besides the error", plural(h.orN, "value", "values"), plural(len(f.results), "value", "values"))
		case isHeader || inLit:
			return fail("? or is only allowed when ? ends the statement")
		}
	}
	if h.kind == "msg" || h.kind == "wrap" {
		if s.is(h.end, token.STRING) || s.is(h.end, token.IDENT) || s.is(h.end, token.INT) {
			return fail("unexpected %s after ? handler", s.toks[h.end].text)
		}
	}
	next := h.end
	if h.kind == "match" {
		next = s.matchGroup(h.end) + 1
	}
	comment, afterComment := s.trailing(next)
	for s.is(next, token.COMMENT) {
		next++
	}
	atEnd := !inLit && (s.is(next, token.SEMICOLON) || s.is(next, token.RBRACE) || s.is(next, token.EOF))

	info, known := s.opts.Sites[id]
	opStart := s.operandStart()
	opText := ""
	if opStart >= s.stmtStart && opStart < len(s.out) {
		opText = joinPieces(s.out[opStart:])
	} else if op := max(topLevel(stmt, ":="), topLevel(stmt, "=")); op >= 0 {
		opText = joinPieces(stmt[op+1:])
	} else if head == "return" {
		opText = joinPieces(stmt[1:])
	} else {
		opText = joinPieces(stmt)
	}
	s.sites = append(s.sites, Site{ID: id, Off: qoff, OpText: opText})
	if known && info.Err != "" {
		s.softAt(qoff, "%s", info.Err)
		known = false
	}
	qdir := s.dir(qoff)

	if (head == "go" || head == "defer") && atEnd {
		return fail("? cannot be applied to a %s call: its error would be lost; wrap the call in a closure and handle the error there", head)
	}
	if head == "var" && atEnd {
		return s.varForm(i, id, h, f, stmt, info, known, comment, afterComment)
	}

	// Формы на уровне оператора: операнд `?` — весь RHS / всё выражение.
	stmtForm := atEnd && head != "go" && head != "defer" && head != "var" && !isHeader
	var pre []string
	var init, post, e string
	isRet := false
	if stmtForm {
		switch {
		case head == "return":
			if len(stmt) == 1 {
				return fail("? must follow an expression")
			}
			if (opStart >= 0 && opStart != s.stmtStart+1) || topLevel(stmt[1:], ",") >= 0 {
				stmtForm = false
				break
			}
			isRet = true
			expr := parenIfBrace(s.userText(stmt[1:]))
			f.retDepth = -1
			m := len(f.results)
			if known {
				m = info.Values
			}
			switch {
			case len(f.results) == 0 && !f.panicMode && s.bp != nil && h.kind == "" && m == 0:
				s.out = append(s.out[:s.stmtStart], piece{gap: stmt[0].gap, text: "return " + expr, off: qoff, synth: true, ret: true})
				s.skip(h.end - 1)
				return h.end
			case f.panicMode || len(f.results) == 0:
				e = s.errName(f, id, true, opText)
				init = fmt.Sprintf("%s%s := %s%s", underscores(m), e, expr, qdir)
				post = "return"
				if !f.panicMode {
					post = "return nil"
				}
			default:
				if known && m != len(f.results) {
					s.softAt(qoff, "%s? returns %s, but the function returns %s", opText, plural(m, "value", "values"), plural(len(f.results), "value", "values"))
					m = len(f.results)
				}
				if s.bp != nil && s.bp.ReturnDirect && h.kind == "" {
					s.out = append(s.out[:s.stmtStart], piece{gap: stmt[0].gap, text: "return " + expr, off: qoff, synth: true, ret: true})
					s.skip(h.end - 1)
					return h.end
				}
				e = s.errName(f, id, false, opText)
				tmps := make([]string, m)
				for k := range tmps {
					tmps[k] = s.valName(f, id, k, opText)
				}
				op := ":="
				if s.bp != nil && s.declared(e) && m == 0 {
					op = "="
				}
				pre = []string{fmt.Sprintf("%s, %s %s %s%s", strings.Join(tmps, ", "), e, op, expr, qdir)}
				s.markDecl(e)
				post = fmt.Sprintf("return %s, nil", strings.Join(tmps, ", "))
			}
		default:
			op := topLevel(stmt, ":=")
			if op < 0 {
				op = topLevel(stmt, "=")
			}
			if op < 0 {
				if hasCompoundAssign(stmt) || (opStart >= 0 && opStart != s.stmtStart) {
					stmtForm = false
					break
				}
				m := 0
				if known {
					m = info.Values
				}
				if code, ok := s.bpShortcut(f, h, stmt, m, next); ok {
					s.out = append(s.out[:s.stmtStart], piece{gap: stmt[0].gap, text: code, off: qoff, synth: true, ret: true})
					s.skip(h.end - 1)
					return h.end
				}
				x := parenIfBrace(s.userText(stmt))
				if s.bp == nil || s.bp.InlineIf || h.kind == "match" {
					e = s.errName(f, id, true, opText)
					init = fmt.Sprintf("%s%s := %s%s", underscores(m), e, x, qdir)
				} else {
					e = s.errName(f, id, false, opText)
					op := ":="
					if s.declared(e) {
						op = "="
					}
					pre = []string{fmt.Sprintf("%s%s %s %s", underscores(m), e, op, x)}
					s.markDecl(e)
				}
				break
			}
			if (opStart >= 0 && opStart != s.stmtStart+op+1) || topLevel(stmt[op+1:], ",") >= 0 {
				stmtForm = false
				break
			}
			if op+1 >= len(stmt) {
				return fail("? must follow an expression")
			}
			lhsN := topLevelCount(stmt[:op], ",") + 1
			if known && lhsN != info.Values {
				s.softAt(qoff, "assignment mismatch: %s but %s? returns %s", plural(lhsN, "variable", "variables"), opText, plural(info.Values, "value", "values"))
			}
			lhs, rhs := s.userText(stmt[:op]), s.userText(stmt[op+1:])
			e = s.errName(f, id, false, opText)
			switch {
			case stmt[op].text == ":=":
				pre = []string{fmt.Sprintf("%s, %s := %s%s", lhs, e, rhs, qdir)}
			case s.bp != nil && s.declared(e):
				pre = []string{fmt.Sprintf("%s, %s = %s", lhs, e, rhs)}
			default:
				pre = []string{fmt.Sprintf("var %s error", e), fmt.Sprintf("%s, %s = %s%s", lhs, e, rhs, qdir)}
			}
			s.markDecl(e)
		}
	}

	if !stmtForm {
		if h.kind == "match" {
			return fail("? { ... } is only allowed when ? ends the statement")
		}
		if h.or != "" {
			return fail("? or is only allowed when ? ends the statement")
		}
		return s.hoist(i, h, id, f, info, known, opStart, opText)
	}

	lead := stmt[0].gap
	blankAfter := s.bp != nil && s.bp.BlankAfter && s.moreCode(next)
	if h.kind != "match" {
		onErr := s.onErr(f, h, s.errExpr(h, e))
		code := s.bpBlankBefore() + s.layout(pre, init, e, onErr, post, comment, blankAfter)
		s.out = append(s.out[:s.stmtStart], piece{gap: lead, text: code, off: qoff, synth: true, ret: isRet})
		s.skip(h.end - 1)
		if comment != "" {
			s.skip(afterComment - 1)
			return afterComment
		}
		return h.end
	}

	// f()? { ErrX: ...; default: ... }
	open := s.bpBlankBefore() + s.layout(pre, init, e, "", "", "", false)
	bind := ""
	matchEnd := s.matchGroup(h.end)
	switch {
	case s.bp == nil:
		bind = fmt.Sprintf(" err := %s; _ = err;", e)
	case e != "err":
		bind = fmt.Sprintf("\nerr := %s", e)
		if !s.usesIdent(h.end, matchEnd, "err") {
			bind += "\n_ = err"
		}
	}
	code := open + bind + " switch {"
	s.out = append(s.out[:s.stmtStart], piece{gap: lead, text: code, off: qoff, synth: true})
	s.skip(h.end)
	s.openBrace(kindMatch)
	tail := ""
	if post != "" {
		tail = post
	}
	s.curBrace().match = &matchCtx{propagate: s.propagate(f, "err"), suffix: tail, anchor: qoff,
		blankAfter: s.bp != nil && s.bp.BlankAfter && s.moreCode(matchEnd+1)}
	return h.end + 1
}

// bpShortcut (backport): идиоматичные сокращения для `expr?` как оператора.
//
//	errors.New("x")?  ->  return errors.New("x")     (конструктор ошибки не бывает nil)
//	f()?  в конце функции, возвращающей только error  ->  return f()
func (s *state) bpShortcut(f *frame, h handler, stmt []piece, m int, next int) (string, bool) {
	if s.bp == nil || h.kind == "match" || m != 0 {
		return "", false
	}
	x := s.userText(stmt)
	if s.neverNil(x) {
		return s.bpBlankBefore() + s.onErr(f, h, s.errExpr(h, x)), true
	}
	if h.kind == "" && !f.panicMode && len(f.results) == 0 && !s.moreCode(next) {
		if b := s.curBrace(); b != nil && b.kind == kindFunc {
			return s.bpBlankBefore() + "return " + x, true
		}
	}
	return "", false
}

// neverNil: выражение заведомо возвращает ненулевую ошибку.
func (s *state) neverNil(x string) bool {
	errorsName, fmtName := "errors", "fmt"
	if n, ok := s.imported["errors"]; ok {
		errorsName = n
	}
	if n, ok := s.imported["fmt"]; ok {
		fmtName = n
	}
	return strings.HasPrefix(x, errorsName+".New(") || strings.HasPrefix(x, fmtName+".Errorf(") ||
		(strings.HasPrefix(x, "&") && strings.HasSuffix(x, "}"))
}

// usesIdent: в токенах (a, b) встречается идентификатор name.
func (s *state) usesIdent(a, b int, name string) bool {
	for k := a; k < b && k < len(s.toks); k++ {
		if s.toks[k].tok == token.IDENT && s.toks[k].text == name {
			return true
		}
	}
	return false
}

// varForm: `var x T = f()?` / `var x = f()?`.
func (s *state) varForm(i, id int, h handler, f *frame, stmt []piece, info SiteInfo, known bool, comment string, afterComment int) int {
	qoff := s.toks[i].off
	fail := func(format string, args ...any) int {
		s.errorAt(qoff, format, args...)
		s.skip(i)
		return i + 1
	}
	eq := topLevel(stmt, "=")
	if len(stmt) < 2 || stmt[1].text == "(" || eq < 0 || eq+1 >= len(stmt) {
		return fail("? is not supported in this var declaration; use name := expr?")
	}
	if h.kind == "match" {
		return fail("? { ... } is not supported in var declarations; use name := expr? { ... }")
	}
	opStart := s.operandStart()
	if (opStart >= 0 && opStart != s.stmtStart+eq+1) || topLevel(stmt[eq+1:], ",") >= 0 {
		return s.hoist(i, h, id, f, info, known, opStart, joinPieces(s.out[max(opStart, s.stmtStart):]))
	}
	k := 1
	for k < eq && isIdent(stmt[k].text) {
		if k+1 < eq && stmt[k+1].text == "," {
			k += 2
			continue
		}
		k++
		break
	}
	names := s.userText(stmt[1:k])
	nNames := topLevelCount(stmt[1:k], ",") + 1
	opText := joinPieces(stmt[eq+1:])
	if known && nNames != info.Values {
		s.softAt(qoff, "assignment mismatch: %s but %s? returns %s", plural(nNames, "variable", "variables"), opText, plural(info.Values, "value", "values"))
	}
	rhs := s.userText(stmt[eq+1:])
	qdir := s.dir(qoff)
	e := s.errName(f, id, false, opText)
	var pre []string
	switch {
	case k == eq:
		pre = []string{fmt.Sprintf("%s, %s := %s%s", names, e, rhs, qdir)}
	case s.bp != nil && s.declared(e):
		pre = []string{fmt.Sprintf("var %s %s", names, s.userText(stmt[k:eq])), fmt.Sprintf("%s, %s = %s%s", joinPieces(stmt[1:k]), e, rhs, qdir)}
	default:
		pre = []string{fmt.Sprintf("var %s %s", names, s.userText(stmt[k:eq])), fmt.Sprintf("var %s error", e), fmt.Sprintf("%s, %s = %s%s", joinPieces(stmt[1:k]), e, rhs, qdir)}
	}
	s.markDecl(e)
	next := h.end
	for s.is(next, token.COMMENT) {
		next++
	}
	blankAfter := s.bp != nil && s.bp.BlankAfter && s.moreCode(next)
	code := s.bpBlankBefore() + s.layout(pre, "", e, s.onErr(f, h, s.errExpr(h, e)), "", comment, blankAfter)
	s.out = append(s.out[:s.stmtStart], piece{gap: stmt[0].gap, text: code, off: qoff, synth: true})
	s.skip(h.end - 1)
	if comment != "" {
		s.skip(afterComment - 1)
		return afterComment
	}
	return h.end
}

func hasCompoundAssign(ps []piece) bool {
	d := 0
	for _, p := range ps {
		switch p.text {
		case "(", "[", "{":
			d++
		case ")", "]", "}":
			d--
		case "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<=", ">>=", "&^=", "++", "--", "<-":
			if d == 0 {
				return true
			}
		}
	}
	return false
}

// hoist обрабатывает `?` внутри выражения. Операнд выносится во временную
// переменную перед текущим оператором. Чтобы сохранить порядок вычисления Go
// (слева направо), предшествующие вызовы в том же операторе выносятся тоже.
//
//	fmt.Println(a(), f(x)?)  ->  t := a(); v, e := f(x); if e != nil {...}; fmt.Println(t, v)
func (s *state) hoist(i int, h handler, id int, f *frame, info SiteInfo, known bool, start int, opText string) int {
	qoff := s.toks[i].off
	fail := func(format string, args ...any) int {
		s.errorAt(qoff, format, args...)
		s.skip(i)
		return i + 1
	}
	if start < s.stmtStart || start >= len(s.out) {
		return fail("cannot apply ? here: expected a call, identifier, selector or index expression before ?")
	}
	cur := len(s.frames)
	for k := s.stmtStart; k < start; k++ {
		if s.out[k].fn > cur {
			continue // тело вложенного замыкания вычисляется не здесь
		}
		switch s.out[k].text {
		case "&&", "||":
			return fail("? on the right side of %s would evaluate %s unconditionally; split the condition into separate statements", s.out[k].text, opText)
		case "else":
			return fail("? is not supported in an else-if condition; compute the value before the if")
		case "<-":
			if s.out[k-1].text != "chan" && (k+1 >= len(s.out) || s.out[k+1].text != "chan") {
				return fail("? after a channel receive in the same expression would change the evaluation order; receive into a variable first")
			}
		}
	}
	m := 1
	if known {
		m = info.Values
	}
	switch {
	case m == 0:
		s.softAt(qoff, "%s? returns only an error, so it has no value to use here; call %s? as a separate statement", opText, opText)
	case m > 1:
		s.softAt(qoff, "%s? returns %s; use it in an assignment: a, b := %s?", opText, plural(m, "value", "values"), opText)
	}

	qdir := s.dir(qoff)
	v := s.valName(f, id, -1, opText)
	e := s.errName(f, id, false, opText)
	operand := s.userText(s.out[start:])
	gap := s.out[start].gap
	s.out = append(s.out[:start], piece{gap: gap, text: v, off: s.out[start].off, synth: true})

	// предшествующие вызовы: выносим, чтобы сохранить порядок вычисления
	var pre []string
	calls := s.siblingCalls(start)
	for n := len(calls) - 1; n >= 0; n-- { // справа налево, чтобы индексы не съезжали
		c := calls[n]
		text := s.userText(s.out[c[0] : c[1]+1])
		t := fmt.Sprintf("__qgoT%d_%d", id, n)
		if s.bp != nil {
			t = s.uniq(f, niceName(joinPieces(s.out[c[0]:c[1]+1])))
		}
		pre = append([]string{fmt.Sprintf("%s := %s", t, text)}, pre...)
		g := s.out[c[0]].gap
		rest := append([]piece{{gap: g, text: t, off: s.out[c[0]].off, synth: true}}, s.out[c[1]+1:]...)
		s.out = append(s.out[:c[0]], rest...)
	}
	op := ":="
	pre = append(pre, fmt.Sprintf("%s, %s %s %s%s", v, e, op, operand, qdir))
	s.markDecl(e)

	lead := s.out[s.stmtStart].gap
	text := s.bpBlankBefore() + s.layout(pre, "", e, s.onErr(f, h, s.errExpr(h, e)), "", "", false)
	if s.bp == nil {
		text += ";"
		s.out[s.stmtStart].gap = " "
	} else {
		s.out[s.stmtStart].gap = "\n"
		if s.bp.BlankAfter {
			s.out[s.stmtStart].gap = "\n\n"
		}
	}
	ins := piece{gap: lead, text: text, off: qoff, synth: true}
	s.out = append(s.out, piece{})
	copy(s.out[s.stmtStart+1:], s.out[s.stmtStart:])
	s.out[s.stmtStart] = ins
	if f := s.top(); f != nil && f.retDepth >= 0 && f.retIdx >= s.stmtStart {
		f.retIdx++
	}
	s.stmtStart++
	s.skip(h.end - 1)
	return h.end
}

// pureCallees — вызовы без побочных эффектов, которые не нужно выносить.
var pureCallees = map[string]bool{
	"len": true, "cap": true, "string": true, "int": true, "int8": true, "int16": true,
	"int32": true, "int64": true, "uint": true, "uint8": true, "uint16": true, "uint32": true,
	"uint64": true, "uintptr": true, "float32": true, "float64": true, "byte": true, "rune": true,
	"bool": true, "complex64": true, "complex128": true, "error": true, "any": true,
	"min": true, "max": true, "real": true, "imag": true, "complex": true,
}

// siblingCalls находит в операторе (до позиции end) завершённые вызовы,
// которые Go вычислил бы раньше операнда `?`. Учитываются только внешние вызовы.
// Индексы — [начало, закрывающая скобка], по возрастанию.
func (s *state) siblingCalls(end int) [][2]int {
	var calls [][2]int
	cur := len(s.frames)
	for k := s.stmtStart; k < end; k++ {
		if s.out[k].text != ")" || s.out[k].fn > cur {
			continue // вызовы внутри тел замыканий выполняются при вызове замыкания
		}
		open := s.matchBack(k)
		if open <= s.stmtStart {
			continue
		}
		p := s.out[open-1]
		if p.text == "}" && p.fn > cur { // func(){...}() — вызов замыкания целиком
			if cs := s.funcLitStart(open-1, s.stmtStart); cs >= 0 {
				for len(calls) > 0 && calls[len(calls)-1][0] >= cs {
					calls = calls[:len(calls)-1]
				}
				calls = append(calls, [2]int{cs, k})
			}
			continue
		}
		if !(isIdent(p.text) || p.text == ")" || p.text == "]" || p.synth) {
			continue
		}
		cs := s.primaryStart(open-1, s.stmtStart)
		if cs < 0 {
			continue
		}
		if cs == open-1 && pureCallees[p.text] {
			continue
		}
		// синтетическая переменная — уже вынесенное значение
		if p.synth && cs == open-1 && strings.HasPrefix(p.text, "__qgo") {
			continue
		}
		// убираем вложенные (они внутри уже найденного) и заменяем объемлющими
		for len(calls) > 0 && calls[len(calls)-1][0] >= cs {
			calls = calls[:len(calls)-1]
		}
		calls = append(calls, [2]int{cs, k})
	}
	// вызов, который сам содержит end (объемлющий), сюда не попадёт: его `)` правее end
	return calls
}

// funcLitStart: начало литерала функции (кусок `func`), чья закрывающая `}`
// стоит в позиции j. Тело замыкания выведено на большей глубине функций.
func (s *state) funcLitStart(j, lo int) int {
	cur := len(s.frames)
	k := j
	for k >= lo && s.out[k].fn > cur {
		k--
	}
	if k < lo || s.out[k].text != "{" {
		return -1
	}
	for k--; k >= lo; k-- {
		switch t := s.out[k].text; t {
		case "func":
			return k
		case ")", "]":
			o := s.matchBack(k)
			if o < 0 {
				return -1
			}
			k = o
		}
	}
	return -1
}

// matchBack возвращает индекс открывающей скобки для закрывающей в позиции k.
func (s *state) matchBack(k int) int {
	d := 0
	for ; k >= s.stmtStart; k-- {
		switch s.out[k].text {
		case ")", "]", "}":
			d++
		case "(", "[", "{":
			d--
		}
		if d == 0 {
			return k
		}
	}
	return -1
}

var goKeywords = map[string]bool{}

func init() {
	for t := token.BREAK; t <= token.VAR; t++ {
		goKeywords[t.String()] = true
	}
}

func isIdent(t string) bool {
	if t == "" || goKeywords[t] {
		return false
	}
	for k := 0; k < len(t); k++ {
		if !isIdentByte(t[k]) {
			return false
		}
	}
	return !(t[0] >= '0' && t[0] <= '9')
}

// operandStart ищет начало первичного выражения, оканчивающегося в конце out.
func (s *state) operandStart() int {
	return s.primaryStart(len(s.out)-1, s.stmtStart)
}

// primaryStart: начало первичного выражения (a.b(x)[i].(T)(y)), заканчивающегося в k.
func (s *state) primaryStart(k, lo int) int {
	for k >= lo {
		p := s.out[k]
		t := p.text
		switch {
		case t == ")" || t == "]":
			open := s.matchBack(k)
			if open < lo || open < 0 {
				return -1
			}
			if open-1 >= lo {
				q := s.out[open-1]
				if isIdent(q.text) || q.text == ")" || q.text == "]" || (q.synth && isIdent(q.text)) {
					k = open - 1
					continue
				}
				if q.text == "." && t == ")" { // x.(T)
					k = open - 2
					continue
				}
				if q.text == "}" {
					return -1 // func(){}() / T{}[i] — не поддерживаем
				}
			}
			return open
		case isIdent(t) || p.synth && isIdent(t):
			if k-1 >= lo && s.out[k-1].text == "." {
				k -= 2
				continue
			}
			return k
		default:
			return -1
		}
	}
	return -1
}

func parenIfBrace(x string) string {
	if strings.Contains(x, "{") {
		return "(" + x + ")"
	}
	return x
}

// userText склеивает куски пользовательского кода, сохраняя исходные
// пробелы и проставляя директивы позиций.
func (s *state) userText(ps []piece) string {
	var sb strings.Builder
	need := true
	for k, p := range ps {
		if k > 0 {
			sb.WriteString(p.gap)
		}
		if need && !p.synth && !p.comment && p.text != "" {
			sb.WriteString(s.dir(p.off))
			need = false
		}
		sb.WriteString(p.text)
		if p.synth {
			need = true
		}
	}
	return strings.TrimSpace(sb.String())
}

// joinPieces — текст без директив (для сообщений).
func joinPieces(ps []piece) string {
	var sb strings.Builder
	for k, p := range ps {
		if k > 0 {
			sb.WriteString(p.gap)
		}
		sb.WriteString(p.text)
	}
	return strings.Join(strings.Fields(sb.String()), " ")
}

func topLevelCount(ps []piece, want string) int {
	n, d := 0, 0
	for _, p := range ps {
		switch p.text {
		case "(", "[", "{":
			d++
		case ")", "]", "}":
			d--
		default:
			if d == 0 && p.text == want {
				n++
			}
		}
	}
	return n
}

func topLevel(ps []piece, want string) int {
	d := 0
	for k, p := range ps {
		switch p.text {
		case "(", "[", "{":
			d++
		case ")", "]", "}":
			d--
		default:
			if d == 0 && p.text == want {
				return k
			}
		}
	}
	return -1
}

// SortSites упорядочивает сайты по ID (для детерминированности).
func SortSites(ss []Site) { sort.Slice(ss, func(a, b int) bool { return ss[a].ID < ss[b].ID }) }
