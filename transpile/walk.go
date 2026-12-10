package transpile

import (
	"fmt"
	"go/token"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------- вывод

func (s *state) emit(i int) {
	k := s.toks[i]
	gap := ""
	if k.off > s.prevEnd {
		gap = string(s.src[s.prevEnd:k.off])
	}
	s.out = append(s.out, piece{gap: gap, text: k.text, off: k.off, comment: k.tok == token.COMMENT, fn: len(s.frames)})
	s.prevEnd = max(s.prevEnd, k.end)
}

// emitBeforeComments добавляет синтетический кусок перед хвостовыми
// комментариями: иначе код после `// ...` оказался бы внутри комментария.
func (s *state) emitBeforeComments(gap, text string, anchor int) {
	k := len(s.out)
	for k > 0 && (s.out[k-1].comment || (s.out[k-1].text == "" && !s.out[k-1].synth)) {
		k--
	}
	p := piece{gap: gap, text: text, off: anchor, synth: true}
	if k == len(s.out) {
		s.out = append(s.out, p)
		return
	}
	// пробелы перед комментарием остаются перед ним
	s.out = append(s.out, piece{})
	copy(s.out[k+1:], s.out[k:])
	s.out[k] = p
}

// prevText — текст последнего значимого куска вывода.
func (s *state) prevText() string {
	for k := len(s.out) - 1; k >= 0; k-- {
		if p := s.out[k]; !p.comment && p.text != "" {
			return p.text
		}
	}
	return ""
}

func (s *state) emitSynth(gap, text string, anchor int) {
	s.out = append(s.out, piece{gap: gap, text: text, off: anchor, synth: true, fn: len(s.frames)})
}

func (s *state) skip(i int) { s.prevEnd = max(s.prevEnd, s.toks[i].end) }

func (s *state) top() *frame {
	if len(s.frames) == 0 {
		return nil
	}
	return s.frames[len(s.frames)-1]
}

func (s *state) curBrace() *braceCtx {
	if len(s.braces) == 0 {
		return nil
	}
	return &s.braces[len(s.braces)-1]
}

// inStmtCtx: мы в блоке операторов (а не в литерале или в теле типа).
func (s *state) inStmtCtx() bool {
	b := s.curBrace()
	return b != nil && (b.kind == kindBlock || b.kind == kindFunc || b.kind == kindMatch)
}

// ---------------------------------------------------------------- основной цикл

func (s *state) run() {
	for i := 0; i < len(s.toks); {
		k := s.toks[i]
		switch k.tok {
		case token.EOF:
			s.emit(i)
			return
		case token.PACKAGE:
			s.emit(i)
			if s.is(i+1, token.IDENT) && s.pkgIdx < 0 {
				s.emit(i + 1)
				s.pkgIdx = len(s.out) - 1
				i++
			}
		case token.FUNC:
			// `[]func() error{...}`, `map[K]func(){...}`: func после `]` — тип
			// элемента composite literal, `{` открывает литерал, а не тело
			i = s.funcHeader(i, s.prevText() == "]")
			continue
		case token.IMPORT:
			if s.depth == 0 {
				s.noteImports(i)
			}
			s.emit(i)
		case token.ILLEGAL:
			if s.isQ(i) {
				i = s.question(i)
				continue
			}
			s.emit(i)
		case token.IDENT:
			if strings.HasPrefix(k.text, "__qgo") {
				s.errorf(i, "identifier %s is reserved by qgo", k.text)
			}
			s.emit(i)
		case token.RETURN:
			s.emit(i)
			if f := s.top(); f != nil && f.try && !f.panicMode {
				f.retDepth, f.retIdx = s.depth, len(s.out)-1
			}
		case token.SEMICOLON:
			s.closeReturn()
			s.noteLastStmt()
			inHeader := s.inHeader()
			s.emit(i)
			if s.inStmtCtx() && !inHeader {
				s.stmtStart = len(s.out)
			}
		case token.LBRACE:
			kind := s.classifyBrace()
			s.emit(i)
			s.openBrace(kind)
		case token.RBRACE:
			s.closeReturn()
			s.noteLastStmt()
			s.implicitReturn()
			if b := s.curBrace(); b != nil && b.kind == kindMatch {
				m := b.match
				if s.bp == nil {
					if !m.hasDefault {
						sep := "; "
						if last := s.out[len(s.out)-1]; last.synth && strings.HasSuffix(last.text, "switch {") {
							sep = " " // пустой блок: `switch { default: ... }`
						}
						s.emitBeforeComments("", sep+"default: "+m.propagate, m.anchor)
					}
					s.emit(i)
					tail := " }"
					if m.suffix != "" {
						tail += "; " + m.suffix
					}
					s.emitSynth("", tail, m.anchor)
				} else {
					if !m.hasDefault {
						s.emitSynth("", "\ndefault:\n"+m.propagate, m.anchor)
					}
					s.emit(i)
					tail := "\n}"
					if m.suffix != "" {
						tail += "\n" + m.suffix
					}
					if m.blankAfter {
						tail += "\n"
					}
					s.emitSynth("", tail, m.anchor)
				}
				s.out[len(s.out)-1].ret = m.suffix != ""
			} else {
				s.emit(i)
			}
			s.closeBrace()
		case token.COMMENT:
			atStart := s.stmtStart == len(s.out)
			s.emit(i)
			if atStart {
				s.stmtStart = len(s.out)
			}
		case token.CASE, token.DEFAULT:
			s.emit(i)
			if s.inStmtCtx() {
				s.caseColon = true
			}
		case token.COLON:
			if b := s.curBrace(); b != nil && b.kind == kindMatch && s.paren == 0 {
				s.caseColon = false
				s.matchLabel(i, b.match)
				s.emit(i)
				s.stmtStart = len(s.out)
				b.decl = nil // каждая ветка — своя область видимости
				break
			}
			label := s.paren == 0 && s.inStmtCtx() && !s.caseColon &&
				s.stmtStart == len(s.out)-1 && isIdent(s.out[s.stmtStart].text)
			s.emit(i)
			switch {
			case s.caseColon && s.paren == 0 && s.inStmtCtx():
				s.caseColon = false
				s.stmtStart = len(s.out)
				s.curBrace().decl = nil // каждая ветка case — своя область видимости
			case label:
				// `loop:` — метка; после неё нет `;`, но помеченный оператор
				// (`for`, `switch`, ...) начинается здесь: иначе его заголовок
				// не распознаётся и `{` принимается за composite literal
				s.stmtStart = len(s.out)
			}
		case token.LPAREN, token.LBRACK:
			s.paren++
			s.emit(i)
		case token.RPAREN, token.RBRACK:
			s.paren--
			s.emit(i)
		default:
			s.emit(i)
		}
		i++
	}
}

// noteImports запоминает импорты файла (для backport: имена errors/fmt/log
// и место, куда добавить недостающие).
func (s *state) noteImports(i int) {
	first := s.importIdx < 0
	if first {
		s.importIdx = len(s.out) // piece `import` будет добавлен следом
	}
	spec := func(j int) int { // разбирает [имя] "путь", возвращает индекс строки
		name := ""
		if s.is(j, token.IDENT) || s.is(j, token.PERIOD) {
			name = s.toks[j].text
			j++
		}
		if s.is(j, token.STRING) {
			if p, err := strconv.Unquote(s.toks[j].text); err == nil {
				if name == "" {
					name = p[strings.LastIndexByte(p, '/')+1:]
				}
				if name != "_" && name != "." {
					s.imported[p] = name
				}
			}
		}
		return j
	}
	if s.is(i+1, token.LPAREN) {
		end := s.matchGroup(i + 1)
		if first {
			s.importGrp = true
		}
		for j := i + 2; j < end; j++ {
			if s.is(j, token.IDENT) || s.is(j, token.PERIOD) || s.is(j, token.STRING) {
				j = spec(j)
			}
		}
		return
	}
	j := spec(i + 1)
	if first {
		// индекс piece строки импорта: `import` [имя] "путь"
		s.importEnd = s.importIdx + (j - i)
	}
}

// inHeader: текущий оператор — заголовок if/for/switch, чей блок ещё не открыт
// (явные `;` внутри заголовка не завершают оператор).
func (s *state) inHeader() bool {
	if s.stmtStart >= len(s.out) || s.paren != 0 {
		return false
	}
	switch s.out[s.stmtStart].text {
	case "if", "for", "switch":
	default:
		return false
	}
	last := s.out[len(s.out)-1]
	if last.text == "}" && !last.synth && (s.lastClosed == kindBlock || s.lastClosed == kindMatch) {
		return false // блок заголовка уже закрыт
	}
	return true
}

// classifyBrace решает, что открывает `{`: блок, composite literal или тело типа.
// Тела функций открывает funcHeader. Правила повторяют разбор Go: в заголовках
// if/for/switch литерал без скобок допустим только для типов вида []T, [N]T, map[K]V.
func (s *state) classifyBrace() braceKind {
	b := s.curBrace()
	if b != nil && (b.kind == kindLiteral) {
		return kindLiteral
	}
	n := len(s.out)
	prev := ""
	k := n - 1
	for k >= 0 && s.out[k].comment {
		k--
	}
	if k >= 0 {
		prev = s.out[k].text
	}
	switch prev {
	case "struct", "interface":
		return kindType
	}
	if b != nil && b.kind == kindType {
		return kindType
	}
	header := false
	if s.stmtStart < n && s.paren == 0 {
		switch s.out[s.stmtStart].text {
		case "if", "for", "switch", "select":
			header = true
		}
	}
	isCloseLit := prev == "}" && (s.lastClosed == kindLiteral || s.lastClosed == kindType)
	switch {
	case isIdent(prev):
		if !header {
			return kindLiteral
		}
		// в заголовке: литерал только если тип начинается с [ ] / map[...]
		j := k
		for j-2 >= s.stmtStart && s.out[j-1].text == "." && isIdent(s.out[j-2].text) {
			j -= 2
		}
		if j-1 >= 0 && s.out[j-1].text == "]" {
			return kindLiteral
		}
		return kindBlock
	case prev == "]":
		if header {
			return kindBlock
		}
		return kindLiteral
	case prev == "}":
		if header {
			if s.lastClosed == kindType {
				return kindLiteral
			}
			return kindBlock
		}
		if isCloseLit {
			return kindLiteral
		}
		return kindBlock
	}
	return kindBlock
}

func (s *state) openBrace(kind braceKind) {
	s.braces = append(s.braces, braceCtx{kind: kind, prevStmt: s.stmtStart, prevParen: s.paren})
	s.depth++
	if kind == kindLiteral || kind == kindType {
		return
	}
	s.paren = 0
	s.stmtStart = len(s.out)
	s.caseColon = false
}

func (s *state) closeBrace() {
	if len(s.braces) == 0 {
		return
	}
	b := s.braces[len(s.braces)-1]
	s.braces = s.braces[:len(s.braces)-1]
	s.depth--
	s.lastClosed = b.kind
	s.paren = b.prevParen
	if b.kind == kindLiteral || b.kind == kindType {
		return
	}
	s.stmtStart = b.prevStmt
	if b.kind == kindFunc {
		f := s.frames[len(s.frames)-1]
		s.frames = s.frames[:len(s.frames)-1]
		if len(f.zeroVars) > 0 {
			// var zero T в начало тела; все живые индексы out левее openIdx
			var decl []string
			for _, zv := range f.zeroVars {
				decl = append(decl, fmt.Sprintf("var %s %s", zv[0], zv[1]))
			}
			p := piece{gap: "\n", text: strings.Join(decl, "\n") + "\n", synth: true}
			s.out = append(s.out, piece{})
			copy(s.out[f.openIdx+2:], s.out[f.openIdx+1:])
			s.out[f.openIdx+1] = p
		}
	}
}

func (s *state) noteLastStmt() {
	f := s.top()
	if f == nil || f.bodyDepth != s.depth || s.stmtStart >= len(s.out) || !s.inStmtCtx() {
		return
	}
	p := s.out[s.stmtStart]
	last := s.out[len(s.out)-1]
	f.lastRet = p.text == "return" || p.ret || last.ret
}

// implicitReturn: ?-функция без результатов может завершиться, просто дойдя
// до конца тела. Тогда дописываем `return nil`.
func (s *state) implicitReturn() {
	f := s.top()
	if f == nil || !f.try || f.panicMode || len(f.results) != 0 || f.bodyDepth != s.depth || f.lastRet || f.terminating {
		return
	}
	if b := s.curBrace(); b == nil || b.kind != kindFunc {
		return
	}
	anchor := 0
	if len(s.out) > 0 {
		anchor = s.out[len(s.out)-1].off
	}
	if s.bp != nil {
		s.emitSynth("", "\nreturn nil", anchor)
		return
	}
	s.emitBeforeComments("", "; return nil", anchor)
}

// closeReturn дописывает `, nil` к `return` внутри ?-функции.
func (s *state) closeReturn() {
	f := s.top()
	if f == nil || f.retDepth != s.depth {
		return
	}
	f.retDepth = -1
	if f.retIdx >= len(s.out) || s.out[f.retIdx].text != "return" {
		return // оператор с return уже переписан
	}
	vals := s.out[f.retIdx+1:]
	for len(vals) > 0 && (vals[len(vals)-1].comment || vals[len(vals)-1].text == "") {
		vals = vals[:len(vals)-1]
	}
	anchor := s.out[f.retIdx].off
	switch {
	case len(vals) == 0:
		s.emitBeforeComments(" ", "nil", anchor)
	case topLevelCount(vals, ",") == len(f.results):
		// `return a, b, err`: полный набор значений, оставляем как есть
	default:
		s.emitBeforeComments("", ", nil", anchor)
	}
}

// matchLabel превращает `ErrA, ErrB:` в `case errors.Is(err, ErrA) || errors.Is(err, ErrB):`.
func (s *state) matchLabel(i int, m *matchCtx) {
	labels := s.out[s.stmtStart:]
	if len(labels) > 0 && labels[0].text == "case" {
		labels = labels[1:]
	}
	if len(labels) == 0 {
		s.errorf(i, "missing error value before ':' in ? { ... } block")
		return
	}
	if len(labels) == 1 && labels[0].text == "default" {
		if m.hasDefault {
			s.errorf(i, "multiple defaults in ? { ... } block")
		}
		m.hasDefault = true
		return
	}
	var conds []string
	a, d := 0, 0
	for k := 0; k <= len(labels); k++ {
		if k < len(labels) {
			switch labels[k].text {
			case "(", "[", "{":
				d++
			case ")", "]", "}":
				d--
			}
		}
		if k == len(labels) || (labels[k].text == "," && d == 0) {
			if a == k {
				s.errorf(i, "empty error value in ? { ... } label")
				return
			}
			conds = append(conds, fmt.Sprintf("%s.Is(err, %s)", s.pkgName("errors"), s.userText(labels[a:k])))
			a = k + 1
		}
	}
	gap := s.out[s.stmtStart].gap
	s.out = append(s.out[:s.stmtStart], piece{gap: gap, text: "case " + strings.Join(conds, " || "), off: labels[0].off, synth: true})
}
